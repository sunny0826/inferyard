package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const pyCompareVerifyScript = `
import json, sys
from pathlib import Path
from types import SimpleNamespace
from inferyard.contracts.validation import json_bytes
from inferyard.reporting.comparison_report import (
    verify_comparison, verify_repetition_summary, write_comparison, write_repetition_summary,
)

op = sys.argv[1]
payload = json.loads(sys.stdin.read())
if op == "write_compare":
    req = SimpleNamespace(
        left=Path(payload["left"]).resolve(),
        right=Path(payload["right"]).resolve(),
        out=Path(payload["out"]).resolve(),
        comparison_mode=payload.get("mode"),
        left_overhead=Path(payload["left_overhead"]).resolve() if payload.get("left_overhead") else None,
        right_overhead=Path(payload["right_overhead"]).resolve() if payload.get("right_overhead") else None,
    )
    res = write_comparison(req)
elif op == "verify_compare":
    roots = tuple((Path(a).resolve(), Path(b).resolve()) for a, b in payload.get("source_roots", []))
    res = verify_comparison(Path(payload["root"]).resolve(), source_roots=roots)
elif op == "write_repeat":
    res = write_repetition_summary(Path(payload["batch"]).resolve(), Path(payload["out"]).resolve())
elif op == "verify_repeat":
    res = verify_repetition_summary(Path(payload["out"]).resolve())
else:
    raise ValueError(op)
sys.stdout.buffer.write(json_bytes(res))
`

func runPyCompareOp(t *testing.T, op string, payload map[string]any) []byte {
	t.Helper()
	stdin, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return runPython(t, pyCompareVerifyScript, stdin, op)
}

func TestComparisonReportParity(t *testing.T) {
	fx := buildCompareReportsFixtures(t)
	ctx := context.Background()

	t.Run("write_and_bidirectional_verify_with_overhead", func(t *testing.T) {
		tmp := t.TempDir()
		goOut := filepath.Join(tmp, "go-cmp")
		pyOut := filepath.Join(tmp, "py-cmp")
		opts := BuildComparisonOptions{
			Mode:          "model",
			LeftOverhead:  fx.LeftOverhead,
			RightOverhead: fx.RightOverhead,
		}
		goDetails, err := WriteComparison(ctx, fx.LeftRun, fx.RightRun, goOut, opts)
		if err != nil {
			t.Fatalf("WriteComparison: %v", err)
		}
		pyDetails := runPyCompareOp(t, "write_compare", map[string]any{
			"left": fx.LeftRun, "right": fx.RightRun, "out": pyOut,
			"mode": "model", "left_overhead": fx.LeftOverhead, "right_overhead": fx.RightOverhead,
		})
		// In-memory details keep absolute source paths and must match Python byte-for-byte.
		assertJSONParity(t, "WriteComparison details", goDetails, pyDetails)
		// On-disk comparison.json uses relative paths; goOut & pyOut are siblings in tmp so bytes must match identically!
		goDisk, err := os.ReadFile(filepath.Join(goOut, "comparison.json"))
		if err != nil {
			t.Fatal(err)
		}
		pyDisk, err := os.ReadFile(filepath.Join(pyOut, "comparison.json"))
		if err != nil {
			t.Fatal(err)
		}
		assertBytesParity(t, "comparison.json on-disk", goDisk, pyDisk)

		// Bidirectional verify: Go verifies Python output, Python verifies Go output.
		goVer, err := VerifyComparison(ctx, pyOut, nil)
		if err != nil {
			t.Fatalf("Go VerifyComparison(pyOut): %v", err)
		}
		pyVer := runPyCompareOp(t, "verify_compare", map[string]any{"root": goOut})
		assertJSONParity(t, "VerifyComparison result", goVer, pyVer)
		if _, err := ReadVerifiedComparison(ctx, goOut, nil); err != nil {
			t.Fatalf("Go ReadVerifiedComparison(goOut): %v", err)
		}
	})

	t.Run("source_root_remap_and_unsealed_mode_auto", func(t *testing.T) {
		tmp := t.TempDir()
		goOut := filepath.Join(tmp, "go-unsealed")
		pyOut := filepath.Join(tmp, "py-unsealed")
		goDetails, err := WriteComparison(ctx, fx.LeftRun, fx.UnsealedRight, goOut, BuildComparisonOptions{})
		if err != nil {
			t.Fatalf("WriteComparison(unsealed): %v", err)
		}
		pyDetails := runPyCompareOp(t, "write_compare", map[string]any{
			"left": fx.LeftRun, "right": fx.UnsealedRight, "out": pyOut,
		})
		assertJSONParity(t, "WriteComparison unsealed details", goDetails, pyDetails)
		if goDetails["requested_mode"] != nil {
			t.Fatalf("expected requested_mode=nil, got %#v", goDetails["requested_mode"])
		}

		// Relocate the entire comparison output + copied runs and verify with --source-root.
		movedRuns := filepath.Join(tmp, "moved-runs")
		if err := os.MkdirAll(movedRuns, 0o755); err != nil {
			t.Fatal(err)
		}
		movedLeft := copyDirForMutation(t, fx.LeftRun)
		movedRight := copyDirForMutation(t, fx.UnsealedRight)
		// Place copied runs under movedRuns with original basenames.
		dstLeft := filepath.Join(movedRuns, filepath.Base(fx.LeftRun))
		dstRight := filepath.Join(movedRuns, filepath.Base(fx.UnsealedRight))
		if err := os.Rename(movedLeft, dstLeft); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(movedRight, dstRight); err != nil {
			t.Fatal(err)
		}
		origRunsDir := filepath.Dir(fx.LeftRun)
		remaps := [][2]string{{origRunsDir, movedRuns}}

		goVer, err := VerifyComparison(ctx, goOut, remaps)
		if err != nil {
			t.Fatalf("Go VerifyComparison(source_roots): %v", err)
		}
		pyVer := runPyCompareOp(t, "verify_compare", map[string]any{
			"root":         goOut,
			"source_roots": [][]string{{origRunsDir, movedRuns}},
		})
		assertJSONParity(t, "VerifyComparison source_roots", goVer, pyVer)
	})

	t.Run("negative_checks_and_tamper_rejection", func(t *testing.T) {
		tmp := t.TempDir()
		_, err := WriteComparison(ctx, fx.LeftRun, fx.RightRun, filepath.Join(tmp, "bad-ov"), BuildComparisonOptions{
			LeftOverhead: fx.LeftOverhead,
		})
		if !evidence.IsEvidenceCode(err, "both_performance_overhead_sources_required") {
			t.Fatalf("expected both_performance_overhead_sources_required, got %v", err)
		}

		validOut := filepath.Join(tmp, "valid")
		if _, err := WriteComparison(ctx, fx.LeftRun, fx.RightRun, validOut, BuildComparisonOptions{Mode: "model"}); err != nil {
			t.Fatalf("WriteComparison: %v", err)
		}

		// Tamper field -> comparison_recomputation_mismatch
		tampered := copyDirForMutation(t, validOut)
		raw, err := evidence.ReadJSONObject(filepath.Join(tampered, "comparison.json"))
		if err != nil {
			t.Fatal(err)
		}
		raw["difference_direction"] = "left_minus_right"
		b, _ := canonicaljson.MarshalCompact(raw)
		if err := os.WriteFile(filepath.Join(tampered, "comparison.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyComparison(ctx, tampered, nil); !evidence.IsEvidenceCode(err, "comparison_recomputation_mismatch") {
			t.Fatalf("expected comparison_recomputation_mismatch, got %v", err)
		}

		// Extra file -> comparison_format_invalid
		extraDir := copyDirForMutation(t, validOut)
		if err := os.WriteFile(filepath.Join(extraDir, "extra.txt"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyComparison(ctx, extraDir, nil); !evidence.IsEvidenceCode(err, "comparison_format_invalid") {
			t.Fatalf("expected comparison_format_invalid, got %v", err)
		}

		// Unsupported format version -> UnsupportedFormatError
		badFmtDir := copyDirForMutation(t, validOut)
		raw2, _ := evidence.ReadJSONObject(filepath.Join(badFmtDir, "comparison.json"))
		raw2["format_version"] = 4
		b2, _ := canonicaljson.MarshalCompact(raw2)
		if err := os.WriteFile(filepath.Join(badFmtDir, "comparison.json"), b2, 0o600); err != nil {
			t.Fatal(err)
		}
		var ufe *evidence.UnsupportedFormatError
		if _, err := VerifyComparison(ctx, badFmtDir, nil); !errors.As(err, &ufe) || ufe.Artifact != "comparison" {
			t.Fatalf("expected UnsupportedFormatError(comparison), got %v", err)
		}

		// Legacy v5 write & verify succeeds
		v5Out := filepath.Join(tmp, "v5")
		if _, err := WriteComparison(ctx, fx.LeftRun, fx.RightRun, v5Out, BuildComparisonOptions{Mode: "model", LegacyV5: true}); err != nil {
			t.Fatalf("WriteComparison(v5): %v", err)
		}
		if _, err := VerifyComparison(ctx, v5Out, nil); err != nil {
			t.Fatalf("VerifyComparison(v5): %v", err)
		}
	})
}

func TestRepeatReportParity(t *testing.T) {
	fx := buildCompareReportsFixtures(t)
	ctx := context.Background()

	t.Run("write_and_bidirectional_verify", func(t *testing.T) {
		tmp := t.TempDir()
		goOut := filepath.Join(tmp, "go-repeat")
		pyOut := filepath.Join(tmp, "py-repeat")

		goSummary, err := WriteRepeatSummary(ctx, fx.RepeatBatch, goOut)
		if err != nil {
			t.Fatalf("WriteRepeatSummary: %v", err)
		}
		pySummary := runPyCompareOp(t, "write_repeat", map[string]any{"batch": fx.RepeatBatch, "out": pyOut})
		assertJSONParity(t, "WriteRepeatSummary result", goSummary, pySummary)

		for _, name := range []string{"repetition-summary.json", "plan.json", "analysis-0000.json"} {
			goBytes, err := os.ReadFile(filepath.Join(goOut, name))
			if err != nil {
				t.Fatalf("read go %s: %v", name, err)
			}
			pyBytes, err := os.ReadFile(filepath.Join(pyOut, name))
			if err != nil {
				t.Fatalf("read py %s: %v", name, err)
			}
			assertBytesParity(t, "repeat "+name, goBytes, pyBytes)
		}

		goVer, err := VerifyRepeatSummary(ctx, pyOut)
		if err != nil {
			t.Fatalf("Go VerifyRepeatSummary(pyOut): %v", err)
		}
		pyVer := runPyCompareOp(t, "verify_repeat", map[string]any{"out": goOut})
		assertJSONParity(t, "VerifyRepeatSummary result", goVer, pyVer)
	})

	t.Run("unsealed_and_tamper_rejections", func(t *testing.T) {
		tmp := t.TempDir()
		if _, err := WriteRepeatSummary(ctx, fx.UnsealedRepeatBatch, filepath.Join(tmp, "unsealed-out")); !evidence.IsEvidenceCode(err, "original_evidence_unsealed") {
			t.Fatalf("expected original_evidence_unsealed, got %v", err)
		}

		validOut := filepath.Join(tmp, "valid-repeat")
		if _, err := WriteRepeatSummary(ctx, fx.RepeatBatch, validOut); err != nil {
			t.Fatalf("WriteRepeatSummary: %v", err)
		}

		mutateJSON := func(dir, file string, mutate func(map[string]any)) {
			p := filepath.Join(dir, file)
			doc, err := evidence.ReadJSONObject(p)
			if err != nil {
				t.Fatal(err)
			}
			mutate(doc)
			raw, err := canonicaljson.MarshalCompact(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		tPlan := copyDirForMutation(t, validOut)
		mutateJSON(tPlan, "repetition-summary.json", func(d map[string]any) { d["plan_sha256"] = "0" })
		if _, err := VerifyRepeatSummary(ctx, tPlan); !evidence.IsEvidenceCode(err, "repeat_analysis_plan_mismatch") {
			t.Fatalf("expected repeat_analysis_plan_mismatch, got %v", err)
		}

		tGroups := copyDirForMutation(t, validOut)
		mutateJSON(tGroups, "repetition-summary.json", func(d map[string]any) { d["groups"] = []any{} })
		if _, err := VerifyRepeatSummary(ctx, tGroups); !evidence.IsEvidenceCode(err, "repeat_analysis_groups_changed") {
			t.Fatalf("expected repeat_analysis_groups_changed, got %v", err)
		}

		tSources := copyDirForMutation(t, validOut)
		mutateJSON(tSources, "repetition-summary.json", func(d map[string]any) { d["source_runs"] = []any{} })
		if _, err := VerifyRepeatSummary(ctx, tSources); !evidence.IsEvidenceCode(err, "repeat_analysis_sources_changed") {
			t.Fatalf("expected repeat_analysis_sources_changed, got %v", err)
		}

		tInv := copyDirForMutation(t, validOut)
		mutateJSON(tInv, "repetition-summary.json", func(d map[string]any) { d["analysis_files"] = []string{} })
		if _, err := VerifyRepeatSummary(ctx, tInv); !evidence.IsEvidenceCode(err, "repeat_analysis_inventory_changed") {
			t.Fatalf("expected repeat_analysis_inventory_changed, got %v", err)
		}

		tAna := copyDirForMutation(t, validOut)
		mutateJSON(tAna, "analysis-0000.json", func(d map[string]any) { d["reason"] = "tampered_reason" })
		if _, err := VerifyRepeatSummary(ctx, tAna); !evidence.IsEvidenceCode(err, "repeat_analysis_recomputation_mismatch") {
			t.Fatalf("expected repeat_analysis_recomputation_mismatch, got %v", err)
		}
	})
}
