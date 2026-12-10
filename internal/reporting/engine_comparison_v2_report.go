package reporting

import (
	"context"
	"os"
	"path/filepath"
	"sort"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	// EngineComparisonV2FormatVersion is the active engine-comparison.json format version.
	EngineComparisonV2FormatVersion = 2

	engineComparisonResultFile = "engine-comparison.json"
	engineComparisonHTMLFile   = "report.html"
	engineComparisonV1Def      = "engine-comparison.v1"
)

var engineV2MetricOrder = []string{
	"first_content_ms",
	"first_body_text_ms",
	"e2e_ms",
	"output_tokens_per_second",
	"client_decode_interval_ms",
}

// BuildEngineComparisonV2 derives an engine-comparison.v2 JSON document from one frozen plan and
// batch directory without measuring, matching engine_comparison_v2_report.py:build.
func BuildEngineComparisonV2(
	ctx context.Context,
	planPath, batchRoot, outDir string,
	producer map[string]any,
) (map[string]any, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	resolvedOut, err := evidence.ResolvePath(outDir)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	resolvedPlan, err := evidence.ResolvePath(planPath)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	resolvedBatch, err := evidence.ResolvePath(batchRoot)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}

	document, runs, err := analysis.DeriveComparisonV2WithRuns(ctx, resolvedPlan, resolvedBatch)
	if err != nil {
		return nil, err
	}
	data, sourceRuns, err := engineV2SourceData(document, runs, resolvedOut)
	if err != nil {
		return nil, err
	}

	comparisons := map[string]any{}
	if len(asMap(document["bundles"])) > 0 {
		comparisons, err = analysis.BundleComparisons(document, data)
		if err != nil {
			return nil, err
		}
	}

	compBlockers := map[string]struct{}{}
	limitSet := map[string]struct{}{}
	allCompEligible := len(comparisons) > 0
	for _, rawComp := range comparisons {
		comp := asMap(rawComp)
		if !asBool(comp["eligible"]) {
			allCompEligible = false
		}
		if blks, ok := toStringSlice(comp["blockers"]); ok {
			for _, b := range blks {
				compBlockers[b] = struct{}{}
			}
		}
		if lims, ok := toStringSlice(comp["limitations"]); ok {
			for _, l := range lims {
				limitSet[l] = struct{}{}
			}
		}
	}
	eligible := len(comparisons) > 0 && asBool(document["eligible"]) && allCompEligible
	if !eligible {
		limitSet["comparison_output_blocked_no_metrics"] = struct{}{}
	}
	for _, row := range asMapSlice(document["diagnostics"]) {
		compBlockers[asString(row["reason"])] = struct{}{}
	}

	prod := producer
	if len(prod) == 0 {
		prod = map[string]any{"tool_source_sha256": ToolSourceSHA256(defaultToolVersion)}
	}
	planSHA := asMap(document["plan"])["sha256"]

	return map[string]any{
		"schema_version": analysis.SchemaVersion,
		"definition":     analysis.EngineComparisonV2Definition,
		"format_version": EngineComparisonV2FormatVersion,
		"plan":           map[string]any{"path": evidence.RelativeSource(resolvedPlan, resolvedOut), "sha256": planSHA},
		"batch":          map[string]any{"path": evidence.RelativeSource(resolvedBatch, resolvedOut), "plan_sha256": planSHA},
		"run_set":        document["run_set"],
		"handoff":        document["handoff"],
		"history_stop":   document["history_stop"],
		"bundles":        document["bundles"],
		"comparisons":    comparisons,
		"source_runs":    sourceRuns,
		"diagnostics":    document["diagnostics"],
		"eligible":       eligible,
		"blockers":       sortedStringSet(compBlockers),
		"empty_metrics":  engineV2EmptyMetrics(document, comparisons),
		"limitations":    sortedStringSet(limitSet),
		"producer":       prod,
	}, nil
}

// WriteEngineComparisonV2 derives and writes engine-comparison.json (including ineligible blocked
// reports) into outDir, matching cli/src/inferyard/reporting/engine_comparison_v2_report.py:write.
func WriteEngineComparisonV2(ctx context.Context, planPath, batchRoot, outDir string) (map[string]any, error) {
	return WriteEngineComparisonV2WithProducer(ctx, planPath, batchRoot, outDir, nil)
}

// WriteEngineComparisonV2WithProducer derives and writes engine-comparison.json with an optional
// explicit producer override (defaulting to ToolSourceSHA256(defaultToolVersion) when nil).
func WriteEngineComparisonV2WithProducer(
	ctx context.Context,
	planPath, batchRoot, outDir string,
	producer map[string]any,
) (map[string]any, error) {
	if planPath == "" || batchRoot == "" || outDir == "" {
		return nil, &evidence.ContractError{
			Field:  "compare_engines.input",
			Reason: "compare-engines requires --plan, --batch and --out",
		}
	}
	result, err := BuildEngineComparisonV2(ctx, planPath, batchRoot, outDir, producer)
	if err != nil {
		return nil, err
	}
	planInput := planPath
	if info, statErr := os.Stat(planPath); statErr == nil && info.Mode().IsRegular() {
		planInput = filepath.Dir(planPath)
	}
	raw, err := canonicaljson.MarshalCompact(result)
	if err != nil {
		return nil, err
	}
	if err := WriteFiles(outDir, []string{planInput, batchRoot}, map[string][]byte{
		engineComparisonResultFile: raw,
	}); err != nil {
		return nil, err
	}
	return result, nil
}

func engineV2SourceData(
	document map[string]any,
	runs []*analysis.BatchRun,
	resolvedOut string,
) (map[string]*analysis.TrialData, []map[string]any, error) {
	byRunID := make(map[string]*analysis.BatchRun, len(runs))
	for _, br := range runs {
		if br != nil && br.Trial != nil {
			byRunID[asString(br.Trial.Run["run_id"])] = br
		}
	}
	data := make(map[string]*analysis.TrialData, len(runs))
	refs := []map[string]any{}
	for _, row := range asMapSlice(asMap(document["handoff"])["slots"]) {
		runID, ok := row["run_id"].(string)
		if !ok || runID == "" {
			continue
		}
		br := byRunID[runID]
		if br == nil {
			continue
		}
		trial, err := analysis.ComparisonInput(br.Path, true)
		if err != nil {
			return nil, nil, err
		}
		events, _, err := trial.Evidence.JSONL("events.jsonl")
		if err != nil {
			return nil, nil, err
		}
		analysis.AttachFirstBody(trial, events)
		data[runID] = trial
		ref := cloneMap(trial.SourceRef)
		ref["trial_id"] = row["trial_id"]
		ref["path"] = evidence.RelativeSource(asString(ref["path"]), resolvedOut)
		refs = append(refs, ref)
	}
	return data, refs, nil
}

func engineV2EmptyMetrics(document, comparisons map[string]any) []map[string]any {
	out := []map[string]any{}
	if len(comparisons) == 0 {
		return out
	}
	bundleOrder := make([]string, 0, len(comparisons))
	seen := make(map[string]bool, len(comparisons))
	for _, row := range asMapSlice(asMap(document["handoff"])["slots"]) {
		key := asString(row["bundle_key"])
		if key != "" && !seen[key] {
			if _, ok := comparisons[key]; ok {
				seen[key] = true
				bundleOrder = append(bundleOrder, key)
			}
		}
	}
	extraBundles := []string{}
	for k := range comparisons {
		if !seen[k] {
			extraBundles = append(extraBundles, k)
		}
	}
	sort.Strings(extraBundles)
	bundleOrder = append(bundleOrder, extraBundles...)

	for _, bundle := range bundleOrder {
		res := asMap(comparisons[bundle])
		if el, ok := res["eligible"].(bool); !ok || el {
			continue
		}
		blockers, _ := toStringSlice(res["blockers"])
		var reason any
		if len(blockers) > 0 {
			reason = blockers[0]
		}
		verdicts := asMap(res["verdicts"])
		seenMetrics := make(map[string]bool, len(verdicts))
		metricOrder := make([]string, 0, len(verdicts))
		for _, m := range engineV2MetricOrder {
			if _, ok := verdicts[m]; ok {
				seenMetrics[m] = true
				metricOrder = append(metricOrder, m)
			}
		}
		extraMetrics := []string{}
		for m := range verdicts {
			if !seenMetrics[m] {
				extraMetrics = append(extraMetrics, m)
			}
		}
		sort.Strings(extraMetrics)
		metricOrder = append(metricOrder, extraMetrics...)
		for _, metric := range metricOrder {
			if asString(asMap(verdicts[metric])["verdict"]) == "not_eligible" {
				out = append(out, map[string]any{
					"bundle": bundle, "metric": metric, "value": nil, "reason": reason,
				})
			}
		}
	}
	return out
}

func sortedStringSet(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
