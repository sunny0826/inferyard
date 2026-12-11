package reporting

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func TestPublicPackageWriteAndVerify(t *testing.T) {
	fx := generatePublicFixtures(t)
	tmp := t.TempDir()
	ctx := context.Background()

	limits := PublicLimits()
	assertCanonicalValid(t, "PublicLimits", limits)
	if len(limits) == 0 {
		t.Fatal("expected non-empty PublicLimits")
	}

	goOut := filepath.Join(tmp, "go-public")
	goManifest, err := WritePublicPackage(ctx, fx.PrimaryRun, goOut)
	if err != nil {
		t.Fatalf("WritePublicPackage: %v", err)
	}
	assertCanonicalValid(t, "WritePublicPackage", goManifest)
	if asString(goManifest["policy"]) != publicPolicy || asString(goManifest["candidate_id"]) == "" {
		t.Fatalf("unexpected manifest: %#v", goManifest)
	}

	for _, name := range []string{"candidate.json", "redactions.json", "REPRODUCE.md", "manifest.json"} {
		goBytes, err := os.ReadFile(filepath.Join(goOut, name))
		if err != nil {
			t.Fatalf("read go %s: %v", name, err)
		}
		if len(goBytes) == 0 {
			t.Fatalf("empty file %s", name)
		}
		if bytes.Contains(goBytes, []byte("SECRET")) || bytes.Contains(goBytes, []byte("127.0.0.1")) {
			t.Fatalf("%s leaked private text", name)
		}
	}

	for _, tc := range []struct {
		name, src string
	}{
		{"standalone", ""},
		{"with-source", fx.PrimaryRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			goRes, err := VerifyPublicPackage(ctx, goOut, tc.src)
			if err != nil {
				t.Fatalf("VerifyPublicPackage(%s): %v", tc.name, err)
			}
			assertCanonicalValid(t, "VerifyPublicPackage/"+tc.name, goRes)
			if goRes["candidate_id"] != goManifest["candidate_id"] {
				t.Fatalf("candidate_id mismatch: got %v want %v", goRes["candidate_id"], goManifest["candidate_id"])
			}
		})
	}
}

func TestPublicPackageTamperAndErrors(t *testing.T) {
	fx := generatePublicFixtures(t)
	tmp := t.TempDir()
	ctx := context.Background()

	if _, err := WritePublicPackage(ctx, fx.LocalEngineRun, filepath.Join(tmp, "local-pub")); !evidence.IsEvidenceCode(err, "local_engine_public_export_not_supported") {
		t.Fatalf("expected local_engine_public_export_not_supported, got %v", err)
	}

	if _, err := WritePublicPackage(ctx, fx.UnsealedRun, filepath.Join(tmp, "unsealed-pub")); !evidence.IsEvidenceCode(err, "invalid_public_identity_hash") {
		t.Fatalf("expected invalid_public_identity_hash, got %v", err)
	}

	pubDir := filepath.Join(tmp, "tamper-pub")
	if _, err := WritePublicPackage(ctx, fx.PrimaryRun, pubDir); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(pubDir, "private.txt")
	if err := os.WriteFile(extra, []byte("unexpected"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPublicPackage(ctx, pubDir, ""); !evidence.IsEvidenceCode(err, "public_unlisted_files") {
		t.Fatalf("expected public_unlisted_files, got %v", err)
	}
	_ = os.Remove(extra)

	if _, err := VerifyPublicPackage(ctx, pubDir, fx.OtherRun); !evidence.IsEvidenceCode(err, "public_source_projection_mismatch") {
		t.Fatalf("expected public_source_projection_mismatch, got %v", err)
	}

	candPath := filepath.Join(pubDir, "candidate.json")
	origCand, err := os.ReadFile(candPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(candPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPublicPackage(ctx, pubDir, ""); !evidence.IsEvidenceCode(err, "public_hash_mismatch") {
		t.Fatalf("expected public_hash_mismatch, got %v", err)
	}
	if err := os.WriteFile(candPath, origCand, 0o600); err != nil {
		t.Fatal(err)
	}

	candDoc, err := evidence.ReadJSONObject(candPath)
	if err != nil {
		t.Fatal(err)
	}

	// Re-signed legacy public-summary.v4 raises UnsupportedFormatError.
	v4Dir := filepath.Join(tmp, "legacy-v4")
	v4Cand := deepCopyMap(candDoc)
	v4Cand["policy"] = "public-summary.v4"
	v4Cand["format_version"] = 4
	writeResignedPublicPkg(t, v4Dir, v4Cand, "public-summary.v4", nil)
	_, v4Err := VerifyPublicPackage(ctx, v4Dir, "")
	var uf *evidence.UnsupportedFormatError
	if !errors.As(v4Err, &uf) || uf.Artifact != "public-summary" || uf.SavedVersion != "public-summary.v4" ||
		!slices.Equal(uf.SupportedLabels, []string{"public-summary.v5"}) {
		t.Fatalf("expected UnsupportedFormatError for public-summary.v4, got %#v", v4Err)
	}

	// Re-signed tampered REPRODUCE.md raises public_policy_payload_mismatch.
	badReadmeDir := filepath.Join(tmp, "bad-readme")
	writeResignedPublicPkg(t, badReadmeDir, candDoc, publicPolicy, map[string][]byte{
		"REPRODUCE.md": []byte("tampered instructions\n"),
	})
	if _, err := VerifyPublicPackage(ctx, badReadmeDir, ""); !evidence.IsEvidenceCode(err, "public_policy_payload_mismatch") {
		t.Fatalf("expected public_policy_payload_mismatch, got %v", err)
	}

	// Re-signed tampered metric row raises public_metrics_inconsistent.
	badMetricDir := filepath.Join(tmp, "bad-metric")
	badMetricCand := deepCopyMap(candDoc)
	obs := asMapSlice(asMap(badMetricCand["metrics"])["observations"])
	obs[0]["public_comparison_authorized"] = true
	writeResignedPublicPkg(t, badMetricDir, badMetricCand, publicPolicy, nil)
	if _, err := VerifyPublicPackage(ctx, badMetricDir, ""); !evidence.IsEvidenceCode(err, "public_metrics_inconsistent") {
		t.Fatalf("expected public_metrics_inconsistent, got %v", err)
	}

	// Reviewed missing:<reason>:<n> pattern checks.
	vocab, err := publicVocabulary()
	if err != nil {
		t.Fatal(err)
	}
	if !publicIsReviewed("missing:failed:2", vocab) || publicIsReviewed("missing:bogus:2", vocab) || publicIsReviewed("missing:failed:2\n", vocab) {
		t.Fatalf("unexpected publicIsReviewed results for missing patterns")
	}
}

func writeResignedPublicPkg(t *testing.T, dir string, cand map[string]any, policy string, overrideFiles map[string][]byte) {
	t.Helper()
	body := deepCopyMap(cand)
	delete(body, "candidate_id")
	dig, err := canonicalDigest(body)
	if err != nil {
		t.Fatal(err)
	}
	body["candidate_id"] = "candidate-" + dig[:32]
	files, err := publicPayloads(body)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range overrideFiles {
		files[k] = v
	}
	man, err := canonicaljson.MarshalCompact(map[string]any{
		"policy":       policy,
		"candidate_id": body["candidate_id"],
		"files": map[string]any{
			"candidate.json":  evidence.SHA256Bytes(files["candidate.json"]),
			"redactions.json": evidence.SHA256Bytes(files["redactions.json"]),
			"REPRODUCE.md":    evidence.SHA256Bytes(files["REPRODUCE.md"]),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	files["manifest.json"] = man
	if err := WriteFiles(dir, nil, files); err != nil {
		t.Fatal(err)
	}
}
