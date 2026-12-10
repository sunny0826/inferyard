package reporting

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func efBuildComparisonFixtureWithV2Source(t *testing.T, dir string, tamperRebuild bool) {
	t.Helper()
	plan := efPlanV2Dir(t, "Darwin", []any{"vllm", "mlx-lm"})
	rowsA := efCompletedRows(100, 200, false)
	rowsB := efCompletedRows(80, 120, false)
	src0 := filepath.Join(dir, "sources", "0")
	src1 := filepath.Join(dir, "sources", "1")
	runA := efBuildRun(plan, "engine_fit_run.v3", "vllm", "Darwin", "run-a", rowsA, true, nil)
	runB := efBuildRun(plan, "engine_fit_run.v3", "mlx-lm", "Darwin", "run-b", rowsB, true, nil)
	efSealRunDir(t, src0, plan, runA, rowsA, efLegacyV2ManifestDef)
	efSealRunDir(t, src1, plan, runB, rowsB, efManifestDef)

	m0Bytes, err := os.ReadFile(filepath.Join(src0, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	m1Bytes, err := os.ReadFile(filepath.Join(src1, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	d0, _, err := efVerifiedRun(context.Background(), src0, true, nil, nil)
	if err != nil {
		t.Fatalf("prep src0: %v", err)
	}
	d1, _, err := efVerifiedRun(context.Background(), src1, true, nil, nil)
	if err != nil {
		t.Fatalf("prep src1: %v", err)
	}
	comp, err := efBuildComparison([]*efVerifiedRunData{d0, d1}, []string{
		evidence.SHA256Bytes(m0Bytes),
		evidence.SHA256Bytes(m1Bytes),
	})
	if err != nil {
		t.Fatalf("prep comparison: %v", err)
	}
	if tamperRebuild {
		comp["limitations"] = []string{"tampered_limitation"}
	}
	compRaw, err := canonicaljson.MarshalCompact(comp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "comparison.json"), compRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	efWriteCanonFile(t, dir, "manifest.json", map[string]any{
		"schema_version": 3,
		"definition":     efManifestDef,
		"kind":           "comparison",
		"files":          map[string]any{"comparison.json": evidence.SHA256Bytes(compRaw)},
	})
}

func TestEngineFitVerifyLegacyV2AndNegative(t *testing.T) {
	tmp := t.TempDir()
	plan := efPlanV2Dir(t, "Darwin", []any{"vllm"})
	rows := efCompletedRows(100, 200, false)

	// Intact v2 manifest -> UnsupportedFormatError (exit 2).
	v2Intact := filepath.Join(tmp, "v2-intact")
	efSealRunDir(t, v2Intact, plan, efBuildRun(plan, "engine_fit_run.v3", "vllm", "Darwin", "run-v2-ok", rows, true, nil), rows, efLegacyV2ManifestDef)
	t.Run("v2_intact_unsupported_format", func(t *testing.T) {
		_, err := VerifyEngineFit(context.Background(), v2Intact)
		var uf *evidence.UnsupportedFormatError
		if !errors.As(err, &uf) || uf.Artifact != "engine-fit manifest" || uf.SavedVersion != efLegacyV2ManifestDef {
			t.Fatalf("got %v, want UnsupportedFormatError engine-fit manifest / v2", err)
		}
		_, py := efRunPyVerifyOracle(t, v2Intact)
		if py["exit_code"] != float64(2) || py["err"] != "UnsupportedFormat" {
			t.Fatalf("python oracle mismatch: %#v", py)
		}
	})

	// Tampered v2 manifest (hash mismatch on report.html) -> EvidenceError (exit 4).
	v2TamperedHash := filepath.Join(tmp, "v2-tampered-hash")
	efSealRunDir(t, v2TamperedHash, plan, efBuildRun(plan, "engine_fit_run.v3", "vllm", "Darwin", "run-v2-th", rows, true, nil), rows, efLegacyV2ManifestDef)
	if err := os.WriteFile(filepath.Join(v2TamperedHash, "report.html"), []byte("tampered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("v2_tampered_hash_evidence_error", func(t *testing.T) {
		_, err := VerifyEngineFit(context.Background(), v2TamperedHash)
		if !evidence.IsEvidenceCode(err, "engine_fit_hash_mismatch") {
			t.Fatalf("got %v, want engine_fit_hash_mismatch", err)
		}
		_, py := efRunPyVerifyOracle(t, v2TamperedHash)
		if py["exit_code"] != float64(4) || py["err"] != "EvidenceError" {
			t.Fatalf("python oracle mismatch: %#v", py)
		}
	})

	// Tampered v2 manifest (valid hashes, broken semantics) -> EvidenceError (exit 4).
	v2TamperedSem := filepath.Join(tmp, "v2-tampered-semantic")
	badRun := efBuildRun(plan, "engine_fit_run.v3", "vllm", "Darwin", "run-v2-ts", rows, true, nil)
	badRun["diagnostic"] = false
	efSealRunDir(t, v2TamperedSem, plan, badRun, rows, efLegacyV2ManifestDef)
	t.Run("v2_tampered_semantic_evidence_error", func(t *testing.T) {
		_, err := VerifyEngineFit(context.Background(), v2TamperedSem)
		if !evidence.IsEvidenceCode(err, "engine_fit_diagnostic_required") {
			t.Fatalf("got %v, want engine_fit_diagnostic_required", err)
		}
		_, py := efRunPyVerifyOracle(t, v2TamperedSem)
		if py["exit_code"] != float64(4) || py["err"] != "EvidenceError" {
			t.Fatalf("python oracle mismatch: %#v", py)
		}
	})

	// Comparison with intact v2 source -> UnsupportedFormatError (exit 2).
	v2CompIntact := filepath.Join(tmp, "comp-v2-intact")
	efBuildComparisonFixtureWithV2Source(t, v2CompIntact, false)
	t.Run("comparison_v2_source_intact_unsupported_format", func(t *testing.T) {
		_, err := VerifyEngineFit(context.Background(), v2CompIntact)
		var uf *evidence.UnsupportedFormatError
		if !errors.As(err, &uf) || uf.SavedVersion != efLegacyV2ManifestDef {
			t.Fatalf("got %v, want UnsupportedFormatError v2", err)
		}
		_, py := efRunPyVerifyOracle(t, v2CompIntact)
		if py["exit_code"] != float64(2) || py["err"] != "UnsupportedFormat" {
			t.Fatalf("python oracle mismatch: %#v", py)
		}
	})

	// Comparison with v2 source AND tampered rebuild -> EvidenceError (exit 4) BEFORE version gate!
	v2CompTampered := filepath.Join(tmp, "comp-v2-tampered")
	efBuildComparisonFixtureWithV2Source(t, v2CompTampered, true)
	t.Run("comparison_v2_source_tampered_rebuild_evidence_error", func(t *testing.T) {
		_, err := VerifyEngineFit(context.Background(), v2CompTampered)
		if !evidence.IsEvidenceCode(err, "engine_fit_comparison_rebuild_mismatch") {
			t.Fatalf("got %v, want engine_fit_comparison_rebuild_mismatch", err)
		}
		_, py := efRunPyVerifyOracle(t, v2CompTampered)
		if py["exit_code"] != float64(4) || py["err"] != "EvidenceError" {
			t.Fatalf("python oracle mismatch: %#v", py)
		}
	})

	// Lone high and low surrogates rejected as engine_fit_invalid_json.
	t.Run("lone_surrogate_entries", func(t *testing.T) {
		for label, body := range map[string]string{
			"high": `{"definition":"engine_fit_run.v3","bad":"\ud800"}`,
			"low":  `{"definition":"engine_fit_run.v3","bad":"\udc00"}`,
		} {
			dir := filepath.Join(tmp, "lone-surrogate-"+label)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			efWriteCanonFile(t, dir, "plan.json", plan)
			efWriteCanonFile(t, dir, "requests.json", rows)
			if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := VerifyEngineFit(context.Background(), dir)
			if !evidence.IsEvidenceCode(err, "engine_fit_invalid_json") {
				t.Fatalf("%s: got %v, want engine_fit_invalid_json", label, err)
			}
			_, py := efRunPyVerifyOracle(t, dir)
			if py["exit_code"] != float64(4) {
				t.Fatalf("%s: python oracle mismatch: %#v", label, py)
			}
		}
	})

	// Symlink directory, trailing sep, and symlink entry rejection.
	t.Run("symlink_directory_and_entry", func(t *testing.T) {
		realDir := filepath.Join(tmp, "real-for-sym")
		efSealRunDir(t, realDir, plan, efBuildRun(plan, "engine_fit_run.v3", "vllm", "Darwin", "run-sym", rows, true, nil), rows, efManifestDef)
		symDir := filepath.Join(tmp, "sym-dir")
		if err := os.Symlink(realDir, symDir); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, err := VerifyEngineFit(context.Background(), symDir); !evidence.IsEvidenceCode(err, "engine_fit_unsafe_directory") {
			t.Fatalf("symlink dir: got %v, want engine_fit_unsafe_directory", err)
		}
		if _, err := VerifyEngineFit(context.Background(), symDir+string(filepath.Separator)); !evidence.IsEvidenceCode(err, "engine_fit_unsafe_directory") {
			t.Fatalf("symlink dir trailing sep: got %v, want engine_fit_unsafe_directory", err)
		}
		entrySymDir := filepath.Join(tmp, "sym-entry-dir")
		if err := os.MkdirAll(entrySymDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(realDir, "manifest.json"), filepath.Join(entrySymDir, "manifest.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyEngineFit(context.Background(), entrySymDir); !evidence.IsEvidenceCode(err, "engine_fit_unsafe_file") {
			t.Fatalf("symlink manifest: got %v, want engine_fit_unsafe_file", err)
		}
	})

	// Context cancellation.
	t.Run("context_canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := VerifyEngineFit(ctx, v2Intact); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	})
}
