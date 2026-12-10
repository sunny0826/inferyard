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

func TestPublicPackageByteParityAndCrossVerify(t *testing.T) {
	fx := generatePublicFixtures(t)
	tmp := t.TempDir()
	ctx := context.Background()

	pyLimits := runPython(t, `
import sys
from inferyard.reporting.public_package import LIMITS
from inferyard.contracts.validation import json_bytes
sys.stdout.buffer.write(json_bytes(LIMITS))
`, nil)
	assertJSONParity(t, "PublicLimits", PublicLimits(), pyLimits)

	goOut := filepath.Join(tmp, "go-public")
	pyOut := filepath.Join(tmp, "py-public")
	goManifest, err := WritePublicPackage(ctx, fx.PrimaryRun, goOut)
	if err != nil {
		t.Fatalf("WritePublicPackage: %v", err)
	}
	pyManifest := runPython(t, `
import sys
from pathlib import Path
from inferyard.reporting.public_package import write_public
from inferyard.contracts.validation import json_bytes
sys.stdout.buffer.write(json_bytes(write_public(Path(sys.argv[1]), Path(sys.argv[2]))))
`, nil, fx.PrimaryRun, pyOut)
	assertJSONParity(t, "WritePublicPackage/manifest-return", goManifest, pyManifest)

	for _, name := range []string{"candidate.json", "redactions.json", "REPRODUCE.md", "manifest.json"} {
		goBytes, err := os.ReadFile(filepath.Join(goOut, name))
		if err != nil {
			t.Fatalf("read go %s: %v", name, err)
		}
		pyBytes, err := os.ReadFile(filepath.Join(pyOut, name))
		if err != nil {
			t.Fatalf("read py %s: %v", name, err)
		}
		assertBytesParity(t, "WritePublicPackage/"+name, goBytes, pyBytes)
		if bytes.Contains(goBytes, []byte("SECRET")) || bytes.Contains(goBytes, []byte("127.0.0.1")) {
			t.Fatalf("%s leaked private text", name)
		}
	}

	pyVerifyScript := `
import sys
from pathlib import Path
from inferyard.reporting.public_package import verify_public
from inferyard.contracts.validation import json_bytes
src = Path(sys.argv[2]) if len(sys.argv) > 2 and sys.argv[2] else None
sys.stdout.buffer.write(json_bytes(verify_public(Path(sys.argv[1]), src)))
`
	for _, tc := range []struct {
		name, dir, src string
	}{
		{"go-pkg-standalone", goOut, ""},
		{"go-pkg-with-source", goOut, fx.PrimaryRun},
		{"py-pkg-standalone", pyOut, ""},
		{"py-pkg-with-source", pyOut, fx.PrimaryRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			goRes, err := VerifyPublicPackage(ctx, tc.dir, tc.src)
			if err != nil {
				t.Fatalf("VerifyPublicPackage(%s): %v", tc.name, err)
			}
			pyRes := runPython(t, pyVerifyScript, nil, tc.dir, tc.src)
			assertJSONParity(t, "VerifyPublicPackage/"+tc.name, goRes, pyRes)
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
	pyLocalErr := string(runPython(t, `
import sys
from pathlib import Path
from inferyard.errors import EvidenceError
from inferyard.reporting.public_package import write_public
try:
    write_public(Path(sys.argv[1]), Path(sys.argv[2]))
except EvidenceError as exc:
    sys.stdout.write(str(exc))
`, nil, fx.LocalEngineRun, filepath.Join(tmp, "py-local-pub")))
	if pyLocalErr != "local_engine_public_export_not_supported" {
		t.Fatalf("python local engine error = %q", pyLocalErr)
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
	pyV4 := string(runPython(t, `
import sys
from pathlib import Path
from inferyard.errors import UnsupportedFormat
from inferyard.reporting.public_package import verify_public
try:
    verify_public(Path(sys.argv[1]))
except UnsupportedFormat as exc:
    sys.stdout.write(f"{exc.artifact}|{exc.saved}|{','.join(exc.supported)}")
`, nil, v4Dir))
	if pyV4 != "public-summary|public-summary.v4|public-summary.v5" {
		t.Fatalf("python v4 UnsupportedFormat = %q", pyV4)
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
