package analysis

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

// Engine-comparison.v2 definition and stop reason constants matching engine_comparison_v2.py.
const (
	EngineComparisonV2Definition = "engine-comparison.v2"
	ComparisonPlanRequired       = "comparison_plan_required"
	ComparisonHistoryCancelled   = "comparison_history_cancelled"
	ComparisonHistoryFailed      = "comparison_history_failed"
	ComparisonHistoryIncomplete  = "comparison_history_incomplete"
)

// EmptyComparisonDocument constructs an ineligible engine-comparison.v2 document with one diagnostic issue.
func EmptyComparisonDocument(plan map[string]any, planPath string, issue map[string]any, planHashOK bool) map[string]any {
	diagnostics := []map[string]any{}
	appendComparisonDiagnostic(&diagnostics, asString(issue["reason"]), map[string]any{
		"detail": issue["detail"], "error": issue["error"],
	})
	if !planHashOK {
		appendComparisonDiagnostic(&diagnostics, ComparisonPlanHashMismatch, map[string]any{"detail": "batch_plan_mismatch"})
	}
	var planSHA any
	if plan != nil {
		planSHA = plan["plan_sha256"]
	}
	return map[string]any{
		"definition": EngineComparisonV2Definition,
		"plan":       map[string]any{"path": planPath, "sha256": planSHA},
		"run_set": map[string]any{
			"expected_trials": []string{}, "observed_runs": []map[string]any{},
			"missing": []map[string]any{}, "unplanned": []map[string]any{},
			"mismatched": []map[string]any{}, "duplicates": []map[string]any{},
		},
		"handoff":      map[string]any{"slots": []map[string]any{}, "blockers": []map[string]any{}},
		"history_stop": nil,
		"bundles":      map[string]any{},
		"diagnostics":  diagnostics,
		"eligible":     false,
	}
}

// EvaluateEngineComparison evaluates one frozen engine-comparison.v2 document over observed runs,
// matching cli/src/inferyard/analysis/engine_comparison_v2.py:evaluate_comparison.
func EvaluateEngineComparison(
	plan map[string]any,
	runs []map[string]any,
	planPath string,
	planHashOK bool,
	evidenceErrors []map[string]any,
) map[string]any {
	slots, err := ComparisonSlots(plan)
	if err != nil {
		return EmptyComparisonDocument(plan, planPath, map[string]any{
			"reason": ComparisonPlanRequired, "detail": err.Error(),
		}, planHashOK)
	}
	parts := BuildEngineComparisonRunSet(plan, slots, runs, evidenceErrors, planHashOK)
	diags := asMapSlice(parts["diagnostics"])
	return map[string]any{
		"definition":   EngineComparisonV2Definition,
		"plan":         map[string]any{"path": planPath, "sha256": plan["plan_sha256"]},
		"run_set":      parts["run_set"],
		"handoff":      parts["handoff"],
		"history_stop": parts["history_stop"],
		"bundles":      parts["bundles"],
		"diagnostics":  diags,
		"eligible":     len(diags) == 0,
	}
}

// BundleComparisons evaluates ComparePairedBlocks per bundle when document is eligible,
// or emits blocked per-bundle stubs when document is ineligible, matching engine_comparison_v2.bundle_comparisons.
func BundleComparisons(document map[string]any, dataByRunID map[string]*TrialData) (map[string]any, error) {
	bundles := asMap(document["bundles"])
	if !asBool(document["eligible"]) {
		blockerSet := map[string]struct{}{"comparison_overall_blocked": {}}
		diags := asMapSlice(document["diagnostics"])
		for _, row := range diags {
			blockerSet[asString(row["reason"])] = struct{}{}
		}
		blockers := sortedKeys(blockerSet)
		verdicts := make(map[string]any, len(engineBlockMetrics))
		for _, spec := range engineBlockMetrics {
			verdicts[spec.name] = map[string]any{
				"metric_id":        spec.metricID,
				"higher_is_better": spec.higherIsBetter,
				"verdict":          "not_eligible",
			}
		}
		out := make(map[string]any, len(bundles))
		for key := range bundles {
			out[key] = map[string]any{
				"definition":          EngineComparisonV1Definition,
				"eligible":            false,
				"blockers":            slices.Clone(blockers),
				"overall_diagnostics": diags,
				"blocks":              []map[string]any{},
				"verdicts":            deepCopyAny(verdicts),
			}
		}
		return out, nil
	}
	results := make(map[string]any, len(bundles))
	for key, rawGroup := range bundles {
		group := asMap(rawGroup)
		ordered := []*TrialData{}
		for _, blk := range asMapSlice(group["blocks"]) {
			for _, idKey := range []string{"left_run_id", "right_run_id"} {
				rid, ok := blk[idKey].(string)
				if !ok || rid == "" {
					return nil, &EvidenceError{Code: "comparison_bundle_run_missing"}
				}
				td := dataByRunID[rid]
				if td == nil {
					return nil, &EvidenceError{Code: "comparison_bundle_run_missing"}
				}
				ordered = append(ordered, td)
			}
		}
		comp, err := ComparePairedBlocks(ordered)
		if err != nil {
			return nil, err
		}
		results[key] = comp
	}
	return results, nil
}

func v2FailureDoc(
	plan map[string]any,
	planPath, reason, detail string,
	err error,
	includeType bool,
	planHashOK *bool,
) map[string]any {
	issue := map[string]any{"reason": reason, "detail": detail}
	if err != nil {
		if includeType {
			issue["error"] = map[string]any{"type": pythonErrorTypeName(err), "reason": err.Error()}
		} else {
			msg := err.Error()
			if msg == "" {
				msg = pythonErrorTypeName(err)
			}
			issue["error"] = map[string]any{"reason": msg}
		}
	}
	hashOK := true
	if planHashOK != nil {
		hashOK = *planHashOK
	}
	return EmptyComparisonDocument(plan, planPath, issue, hashOK)
}

func batchRunToComparisonEntry(br *BatchRun) map[string]any {
	m := br.Trial.RawMap()
	m["path"] = br.Path
	m["manifest_sealed"] = br.Trial.ManifestSealed
	m["service_drain"] = br.Trial.ServiceDrain
	if evidence.IsLocalConfig(br.Trial.Config) {
		id := br.Trial.Identity
		if id == nil {
			id = map[string]any{}
		}
		m["identity"] = id
	}
	m["service_binding"] = br.ServiceBinding
	m["service_binding_sealed"] = br.ServiceBindingSealed
	return m
}

// DeriveComparisonV2 reads one frozen comparison plan and batch directory and evaluates
// engine-comparison.v2, matching cli/src/inferyard/runtime/history_read.py:derive_comparison_v2.
func DeriveComparisonV2(ctx context.Context, planPath, batchRoot string) (map[string]any, error) {
	doc, _, err := DeriveComparisonV2WithRuns(ctx, planPath, batchRoot)
	return doc, err
}

// DeriveComparisonV2WithRuns returns both the engine-comparison.v2 document and the verified batch runs.
func DeriveComparisonV2WithRuns(ctx context.Context, planPath, batchRoot string) (map[string]any, []*BatchRun, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	planFile := planPath
	if info, err := os.Stat(planFile); err == nil && info.IsDir() {
		planFile = evidence.JoinRaw(planFile, "plan.json")
	}
	planDisplay := filepath.Clean(planFile)
	root, err := evidence.ResolvePath(batchRoot)
	if err != nil {
		return v2FailureDoc(nil, planDisplay, ComparisonHistoryIdentityError, "batch_envelope_invalid", err, false, nil), nil, nil
	}
	frozen, err := config.ReadFrozenPlan(planFile)
	if err != nil {
		return v2FailureDoc(nil, planDisplay, ComparisonPlanRequired, "plan_unreadable", err, true, nil), nil, nil
	}
	if _, _, err := ValidateComparisonPlan(frozen.Plan, frozen.Workloads); err != nil {
		return v2FailureDoc(frozen.Plan, planDisplay, ComparisonPlanRequired, err.Error(), err, true, nil), nil, nil
	}
	metadata, err := evidence.ReadJSONObject(evidence.JoinRaw(root, "batch.json"))
	if err == nil {
		err = evidence.ValidateBatchEnvelope(metadata, "")
	}
	if err != nil {
		return v2FailureDoc(frozen.Plan, planDisplay, ComparisonHistoryIdentityError, "batch_envelope_invalid", err, false, nil), nil, nil
	}
	planHashOK := deepEqualJSON(metadata["plan_sha256"], frozen.Plan["plan_sha256"])
	runsRoot := evidence.JoinRaw(root, "runs")
	if !isRegularDirNoSymlink(runsRoot) {
		return v2FailureDoc(frozen.Plan, planDisplay, ComparisonHistoryIdentityError, "batch_runs_invalid", nil, true, &planHashOK), nil, nil
	}
	hist, err := HistoryDiagnostics(ctx, root, frozen)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return v2FailureDoc(frozen.Plan, planDisplay, ComparisonHistoryIdentityError, "batch_history_unreadable", err, true, &planHashOK), nil, nil
	}
	entries := make([]map[string]any, len(hist.Runs))
	for i, br := range hist.Runs {
		entries[i] = batchRunToComparisonEntry(br)
	}
	doc := EvaluateEngineComparison(frozen.Plan, entries, planDisplay, planHashOK, hist.Diagnostics)
	return doc, hist.Runs, nil
}
