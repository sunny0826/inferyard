package analysis

import (
	"context"
	"strings"
	"testing"
)

func TestEngineComparePairedBlocks(t *testing.T) {
	t.Run("same_asset_mlx_vs_omlx_3_blocks", func(t *testing.T) {
		blocks := []*TrialData{}
		for b := range 3 {
			left := makeLocalEngineTrial(0, "mlx-lm", "/tmp/shared-dir", "4bit", int64(200+b*2), 1_080_000_000, 12)
			right := makeLocalEngineTrial(1, "omlx", "/tmp/shared-dir", "4bit", int64(201+b*2), 1_040_000_000, 12)
			left.Run["run_id"] = "mlx-b" + string(rune('1'+b))
			right.Run["run_id"] = "omlx-b" + string(rune('1'+b))
			right.Requests[0]["t_terminal_ns"] = int64(1_150_000_000)
			right.Requests[0]["t_first_content_ns"] = int64(1_030_000_000)
			blocks = append(blocks, left, right)
		}
		got, err := ComparePairedBlocks(blocks)
		if err != nil {
			t.Fatalf("ComparePairedBlocks same-asset: %v", err)
		}
		assertCanonicalValid(t, "compare_paired_blocks_same_asset", got)
		if !asBool(got["eligible"]) {
			t.Fatalf("expected eligible=true, blockers=%v", got["blockers"])
		}
		if len(asMap(got["verdicts"])) == 0 {
			t.Fatalf("expected non-empty verdicts for same-asset comparison: %#v", got)
		}
	})

	t.Run("cross_format_llama_vs_mlx_with_first_body", func(t *testing.T) {
		blocks := []*TrialData{}
		for b := range 3 {
			left := makeLocalEngineTrial(0, "llama-cpp", "/tmp/m.gguf", "Q4_K_M", int64(300+b*2), 0, 10)
			right := makeLocalEngineTrial(1, "mlx-lm", "/tmp/m-mlx", "4bit", int64(301+b*2), 0, 14)
			left.Run["run_id"] = "llama-b" + string(rune('1'+b))
			right.Run["run_id"] = "mlx-b" + string(rune('1'+b))
			left.Requests[0]["request_id"] = "req-l"
			right.Requests[0]["request_id"] = "req-r"
			AttachFirstBody(left, []map[string]any{
				{"request_id": "req-l", "event_type": "content", "monotonic_ns": int64(1_010_000_000), "data": map[string]any{"text": "<think></think>"}},
				{"request_id": "req-l", "event_type": "content", "monotonic_ns": int64(1_090_000_000), "data": map[string]any{"text": "hello"}},
			})
			AttachFirstBody(right, []map[string]any{
				{"request_id": "req-r", "event_type": "content", "monotonic_ns": int64(1_040_000_000), "data": map[string]any{"text": "hello"}},
			})
			blocks = append(blocks, left, right)
		}
		got, err := ComparePairedBlocks(blocks)
		if err != nil {
			t.Fatalf("ComparePairedBlocks cross-format: %v", err)
		}
		assertCanonicalValid(t, "compare_paired_blocks_cross_format", got)
		verdicts := asMap(got["verdicts"])
		if asString(asMap(verdicts["first_body_text_ms"])["verdict"]) != "mlx-lm" {
			t.Fatalf("expected mlx-lm verdict for L09, got %v", verdicts["first_body_text_ms"])
		}
		if asString(asMap(verdicts["e2e_ms"])["verdict"]) != "display_only_output_length_unmatched" {
			t.Fatalf("expected display_only verdict for L03, got %v", verdicts["e2e_ms"])
		}
	})
}

func TestEngineCompareDeriveV2AndBundles(t *testing.T) {
	t.Run("eligible_6_block_batch", func(t *testing.T) {
		planPath, batchRoot := buildV2BatchFixture(t, true)
		gotDoc, runs, err := DeriveComparisonV2WithRuns(context.Background(), planPath, batchRoot)
		if err != nil {
			t.Fatalf("DeriveComparisonV2WithRuns: %v", err)
		}
		assertCanonicalValid(t, "derive_v2_eligible", gotDoc)
		if !asBool(gotDoc["eligible"]) {
			t.Fatalf("expected eligible=true, diagnostics=%v", gotDoc["diagnostics"])
		}
		if len(runs) != 6 {
			t.Fatalf("expected 6 runs, got %d", len(runs))
		}
		byRunID := make(map[string]*TrialData, len(runs))
		for _, r := range runs {
			ev, _, err := r.Trial.Evidence.Events()
			if err != nil {
				t.Fatalf("read events: %v", err)
			}
			AttachFirstBody(r.Trial, ev)
			byRunID[asString(r.Trial.Run["run_id"])] = r.Trial
		}
		gotBundles, err := BundleComparisons(gotDoc, byRunID)
		if err != nil {
			t.Fatalf("BundleComparisons eligible: %v", err)
		}
		assertCanonicalValid(t, "bundle_comparisons_eligible", gotBundles)
		if len(gotBundles) != 1 {
			t.Fatalf("expected 1 eligible bundle comparison, got %#v", gotBundles)
		}
		for _, v := range gotBundles {
			if !asBool(asMap(v)["eligible"]) {
				t.Fatalf("expected eligible bundle comparison, got %#v", v)
			}
		}
	})

	t.Run("ineligible_batch_and_blocked_bundle_stubs", func(t *testing.T) {
		planPath, batchRoot := buildV2BatchFixture(t, false)
		gotDoc, err := DeriveComparisonV2(context.Background(), planPath, batchRoot)
		if err != nil {
			t.Fatalf("DeriveComparisonV2: %v", err)
		}
		assertCanonicalValid(t, "derive_v2_ineligible", gotDoc)
		if asBool(gotDoc["eligible"]) {
			t.Fatal("expected eligible=false for incomplete/broken handoff batch")
		}
		gotBundles, err := BundleComparisons(gotDoc, map[string]*TrialData{})
		if err != nil {
			t.Fatalf("BundleComparisons blocked: %v", err)
		}
		assertCanonicalValid(t, "bundle_comparisons_blocked", gotBundles)
		if len(gotBundles) != 1 {
			t.Fatalf("expected 1 blocked bundle stub, got %#v", gotBundles)
		}
		for _, v := range gotBundles {
			if asBool(asMap(v)["eligible"]) {
				t.Fatalf("expected blocked bundle stub, got %#v", v)
			}
		}
	})

	t.Run("unreadable_plan_error", func(t *testing.T) {
		tmp := t.TempDir()
		missingPlan := tmp + "/missing-plan.json"
		gotDoc, err := DeriveComparisonV2(context.Background(), missingPlan, tmp)
		if err != nil {
			t.Fatalf("DeriveComparisonV2 missing: %v", err)
		}
		if asBool(gotDoc["eligible"]) {
			t.Fatal("expected eligible=false for missing plan")
		}
		diags := asMapSlice(gotDoc["diagnostics"])
		if len(diags) != 1 || asString(diags[0]["reason"]) != ComparisonPlanRequired || asString(diags[0]["detail"]) != "plan_unreadable" {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
	})

	t.Run("validate_comparison_plan_rejects_bad_shape", func(t *testing.T) {
		badPlan := map[string]any{"experiment": map[string]any{"comparison": map[string]any{"mode": "model", "factor": nil}}}
		if _, _, err := ValidateComparisonPlan(badPlan, nil); err == nil || !strings.Contains(err.Error(), "plan.comparison") {
			t.Fatalf("expected ContractError on plan.comparison, got %v", err)
		}
	})
}
