package analysis

import (
	"fmt"
	"sort"
	"strings"

	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
)

var (
	blockGapLimits = []string{
		"block_gaps_require_separate_predeclared_per_statistic_absolute_ms_tolerance",
		"equal_observed_channel_sequences_do_not_prove_equal_text_chunk_boundaries",
		"block_intervals_are_not_token_itl_or_independent_request_samples",
		"first_event_and_engine_rate_qualification_remain_separate",
		"resource_windows_remain_gated",
		"no_automatic_winner_causal_claim_or_population_confidence",
		"source_observation_eligibility_is_not_rewritten",
	}
	resourceCompLimits = []string{
		"resource_differences_are_for_frozen_matched_observed_windows_only",
		"sample_span_coverage_is_not_continuous_observation_or_true_extrema",
		"host_memory_swap_sensors_are_not_model_exclusive_attribution",
		"cpu_observed_intervals_do_not_become_full_request_totals",
		"latency_and_engine_metrics_keep_their_separate_qualification_gates",
		"no_automatic_winner_causal_claim_or_population_confidence",
		"source_observation_eligibility_is_not_rewritten",
	}
)

// ContextualMetricEligible reports whether one candidate performance metric observation
// has a uniquely matched, eligible right-side entry in comparison["performance_analysis"],
// matching cli/src/inferyard/analysis/candidate_filter.py:contextual_metric_eligible.
func ContextualMetricEligible(comparison, metric map[string]any, caseID string) bool {
	if comparison == nil || metric == nil {
		return false
	}
	pa := asMap(comparison["performance_analysis"])
	if pa == nil || !isTruthy(pa["prerequisites_eligible"]) || isTruthy(pa["blockers"]) {
		return false
	}
	grp := asMap(metric["group"])
	if grp == nil || grp["error_category"] != nil {
		return false
	}
	var wantCase any
	if caseID != "" {
		wantCase = caseID
	}
	cat := grp["category"]
	matches := []map[string]any{}
	for _, row := range asMapSlice(pa["differences"]) {
		if !deepEqualJSON(row["case_id"], wantCase) || !deepEqualJSON(row["category"], cat) {
			continue
		}
		if deepEqualJSON(row["metric_id"], metric["metric_id"]) &&
			deepEqualJSON(row["statistic"], metric["statistic"]) &&
			deepEqualJSON(row["source"], metric["source"]) &&
			deepEqualJSON(row["unit"], metric["unit"]) {
			matches = append(matches, row)
		}
	}
	return len(matches) == 1 && matches[0]["eligible"] == true && deepEqualJSON(matches[0]["right"], metric["value"])
}

func performanceComparison(
	left, right *TrialData,
	comparison map[string]any,
	perfEvidence []map[string]any,
	definition string,
) (map[string]any, error) {
	if err := evidence.RequireVersion(
		map[string]any{"definition": definition}, "definition", []any{"phase2.v3", "phase2.v4"}, "comparison",
	); err != nil {
		return nil, err
	}
	if len(perfEvidence) != 2 {
		return nil, fmt.Errorf("performance evidence must have 2 items, got %d", len(perfEvidence))
	}
	reasonSet := perfPrerequisites(left, right, comparison, perfEvidence)
	lm, rm := asMap(left.Config["model"]), asMap(right.Config["model"])
	sameTokenizer := (lm["local_path"] != nil && deepEqualJSON(lm["local_path"], rm["local_path"]) &&
		lm["template_sha256"] != nil && deepEqualJSON(lm["template_sha256"], rm["template_sha256"])) ||
		verifiedTokenizerEqual(left, right, asMap(comparison["quantization_qualification"]))

	idxL, keysL := indexPerfMetrics(left)
	idxR, keysR := indexPerfMetrics(right)
	allKeys := map[string]perfMetricKey{}
	for k, v := range keysL {
		allKeys[k] = v
	}
	for k, v := range keysR {
		allKeys[k] = v
	}
	sortedK := make([]string, 0, len(allKeys))
	for k := range allKeys {
		sortedK = append(sortedK, k)
	}
	sort.Strings(sortedK)

	firstEvents := [2]map[string]any{
		asMap(asMap(perfEvidence[0]["assessment"])["first_event_assessments"]),
		asMap(asMap(perfEvidence[1]["assessment"])["first_event_assessments"]),
	}
	engineRates := [2]map[string]any{
		asMap(asMap(perfEvidence[0]["assessment"])["engine_rate_assessments"]),
		asMap(asMap(perfEvidence[1]["assessment"])["engine_rate_assessments"]),
	}
	blockGaps := [2]map[string]any{
		asMap(asMap(perfEvidence[0]["assessment"])["block_gap_assessments"]),
		asMap(asMap(perfEvidence[1]["assessment"])["block_gap_assessments"]),
	}
	resPolicies := [2]map[string]any{
		asMap(asMap(left.Plan["experiment"])["resource_comparison"]),
		asMap(asMap(right.Plan["experiment"])["resource_comparison"]),
	}
	firstEventMode := len(firstEvents[0]) > 0 || len(firstEvents[1]) > 0
	engineRateMode := len(engineRates[0]) > 0 || len(engineRates[1]) > 0
	blockGapMode := len(blockGaps[0]) > 0 || len(blockGaps[1]) > 0
	resourceMode := resPolicies[0] != nil || resPolicies[1] != nil

	rows := make([]map[string]any, 0, len(sortedK))
	anyEligible := false
	for _, sk := range sortedK {
		key := allKeys[sk]
		gL, gR := idxL[sk], idxR[sk]
		var mL, mR map[string]any
		if len(gL) == 1 {
			mL = gL[0]
		}
		if len(gR) == 1 {
			mR = gR[0]
		}
		localSet := map[string]struct{}{}
		if len(gL) != 1 || len(gR) != 1 {
			localSet["missing_or_ambiguous_metric_pair"] = struct{}{}
		}
		resWindows := []map[string]any{}
		code, stat := key.code, key.statistic
		switch {
		case (code == "L01" || code == "L02") && firstEventMode:
			a0, a1 := asMap(firstEvents[0][code]), asMap(firstEvents[1][code])
			if a0["passed"] != true || a1["passed"] != true {
				localSet["first_event_overhead_not_qualified_on_both_sides"] = struct{}{}
			}
			if asString(a0["definition"]) != "first_event_abba.v1" ||
				asString(a1["definition"]) != "first_event_abba.v1" ||
				a0["tolerance_ratio"] == nil ||
				!deepEqualJSON(a0["tolerance_ratio"], a1["tolerance_ratio"]) {
				localSet["first_event_overhead_contract_mismatch"] = struct{}{}
			}
		case (code == "L06" || code == "L07") && engineRateMode:
			cohorts := [2][]map[string]any{
				perfCohort(left, key.category, key.caseID, false),
				perfCohort(right, key.category, key.caseID, false),
			}
			for _, r := range engineRatePairReasons(code, [2]map[string]any{asMap(engineRates[0][code]), asMap(engineRates[1][code])}, cohorts) {
				localSet[r] = struct{}{}
			}
			wantSrc := timing.Definition
			if key.caseID == nil {
				wantSrc = "verified_engine_timings"
			}
			if asString(key.source) != wantSrc {
				localSet["engine_timing_source_not_verified"] = struct{}{}
			}
		case code == "L05" && blockGapMode:
			cohorts := [2][]map[string]any{
				perfCohort(left, key.category, key.caseID, true),
				perfCohort(right, key.category, key.caseID, true),
			}
			for _, r := range blockGapPairReasons(stat, [2]map[string]any{asMap(blockGaps[0][stat]), asMap(blockGaps[1][stat])}, cohorts) {
				localSet[r] = struct{}{}
			}
			if key.caseID == nil || asString(key.source) != "decoded_delta_arrivals" {
				localSet["block_gap_requires_per_request_decoded_arrivals"] = struct{}{}
			}
		case strings.HasPrefix(code, "C") && resourceMode:
			cohorts := [2][]map[string]any{
				perfCohort(left, key.category, key.caseID, true),
				perfCohort(right, key.category, key.caseID, true),
			}
			var refused []string
			refused, resWindows = compareResourceWindows(left, right, [2]map[string]any{mL, mR}, cohorts, resPolicies)
			for _, r := range refused {
				localSet[r] = struct{}{}
			}
		case code != "L03" && code != "L04":
			localSet["metric_specific_comparison_qualification_pending"] = struct{}{}
		}
		if (code == "L04" || (engineRateMode && (code == "L06" || code == "L07")) || (blockGapMode && code == "L05")) && !sameTokenizer {
			localSet["tokenizer_identity_not_proven_equal"] = struct{}{}
		}
		checkSideMetrics(localSet, [2]*TrialData{left, right}, [2]map[string]any{mL, mR}, key, resourceMode, blockGapMode, resWindows)
		if mL != nil && mR != nil && (!deepEqualJSON(mL["definition_version"], mR["definition_version"]) ||
			!deepEqualJSON(mL["unit"], mR["unit"]) ||
			!deepEqualJSON(mL["layer"], mR["layer"]) ||
			!deepEqualJSON(mL["source"], mR["source"])) {
			localSet["metric_definition_or_unit_mismatch"] = struct{}{}
		}
		var extra map[string]any
		if strings.HasPrefix(code, "C") && resourceMode {
			extra = map[string]any{"resource_windows": resWindows}
		}
		allowed := len(reasonSet) == 0 && len(localSet) == 0
		if allowed {
			anyEligible = true
		}
		rows = append(rows, perfRow(key, mL, mR, allowed, sortedKeys(localSet), extra))
	}

	modeDef, lims := perfModeMetadata(resourceMode, blockGapMode, engineRateMode, firstEventMode)
	return map[string]any{
		"definition":            modeDef,
		"prerequisites_eligible": len(reasonSet) == 0,
		"eligible":              anyEligible,
		"blockers":              sortedKeys(reasonSet),
		"differences":           rows,
		"scope":                 "per_metric_descriptive_right_minus_left",
		"limitations":           lims,
	}, nil
}

func perfModeMetadata(resourceMode, blockGapMode, engineRateMode, firstEventMode bool) (string, []string) {
	switch {
	case resourceMode:
		return "contextual_resource_windows.v1", append([]string(nil), resourceCompLimits...)
	case blockGapMode:
		return "contextual_block_gap_comparison.v1", append([]string(nil), blockGapLimits...)
	case engineRateMode:
		return "contextual_engine_rate_comparison.v1", []string{
			"engine_rates_and_first_events_require_separate_predeclared_overhead_qualification",
			"engine_rates_require_separate_predeclared_qualification_and_equal_processed_cache_work",
			"block_gaps_and_resource_windows_remain_gated",
			"no_automatic_winner_causal_claim_or_population_confidence",
			"source_observation_eligibility_is_not_rewritten",
			"task_outputs_between_sides_may_differ",
		}
	case firstEventMode:
		return "contextual_first_event_comparison.v1", []string{
			"first_events_require_separate_predeclared_overhead_qualification",
			"other_latency_components_engine_rates_and_resource_windows_remain_gated",
			"no_automatic_winner_causal_claim_or_population_confidence",
			"source_observation_eligibility_is_not_rewritten",
			"task_outputs_between_sides_may_differ",
		}
	default:
		return "contextual_e2e_comparison.v1", []string{
			"only_e2e_and_same_tokenizer_e2e_output_rate_currently_qualified",
			"other_latency_components_engine_rates_and_resource_windows_remain_gated",
			"no_automatic_winner_causal_claim_or_population_confidence",
			"source_observation_eligibility_is_not_rewritten",
			"task_outputs_between_sides_may_differ",
		}
	}
}
