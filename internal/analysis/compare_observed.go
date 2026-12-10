package analysis

import (
	"bytes"
	"slices"
	"sort"
	"strings"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/timing"
)

const (
	engineRateContract = "engine_rate_abba.v1"
	blockGapDefinition = "block_gap_abba.v1"
)

var blockStatistics = []string{"min", "p50", "p95", "max"}

func engineRateWork(rate map[string]any) (int64, int64, bool) {
	if rate == nil || asString(rate["source"]) != timing.Definition || rate["reason"] != nil {
		return 0, 0, false
	}
	val, okV := strictFiniteFloat(rate["value"])
	proc, okP := strictInt(rate["processed_tokens"])
	cache, okC := strictInt(rate["cache_tokens"])
	if !okV || val <= 0 || !okP || proc <= 0 || !okC || cache < 0 {
		return 0, 0, false
	}
	return proc, cache, true
}

func engineRatePairReasons(code string, assessments [2]map[string]any, cohorts [2][]map[string]any) []string {
	reasons := []string{}
	if assessments[0]["passed"] != true || assessments[1]["passed"] != true {
		reasons = append(reasons, "engine_rate_overhead_not_qualified_on_both_sides")
	}
	if asString(assessments[0]["definition"]) != engineRateContract ||
		asString(assessments[1]["definition"]) != engineRateContract ||
		asString(assessments[0]["timing_definition"]) != timing.Definition ||
		asString(assessments[1]["timing_definition"]) != timing.Definition ||
		assessments[0]["tolerance_ratio"] == nil ||
		!deepEqualJSON(assessments[0]["tolerance_ratio"], assessments[1]["tolerance_ratio"]) {
		reasons = append(reasons, "engine_rate_overhead_contract_mismatch")
	}
	indexed := [2]map[string]map[string]any{{}, {}}
	for i := range 2 {
		for _, r := range cohorts[i] {
			rates := timing.EngineRates(r)
			indexed[i][asString(r["case_id"])] = asMap(rates[code])
		}
	}
	workBad := len(indexed[0]) == 0 || len(indexed[0]) != len(indexed[1]) ||
		len(cohorts[0]) != len(indexed[0]) || len(cohorts[1]) != len(indexed[1])
	if !workBad {
		for cid, r0 := range indexed[0] {
			r1, ok := indexed[1][cid]
			if !ok {
				workBad = true
				break
			}
			p0, c0, ok0 := engineRateWork(r0)
			p1, c1, ok1 := engineRateWork(r1)
			if !ok0 || !ok1 || p0 != p1 || c0 != c1 {
				workBad = true
				break
			}
		}
	}
	if workBad {
		reasons = append(reasons, "engine_target_processed_or_cache_work_unknown_or_different")
	}
	return reasons
}

func blockGapProjection(row map[string]any) map[string]any {
	capture := asMap(row["arrival_capture"])
	blocks := asMapSlice(row["block_arrivals"])
	start, okS := strictInt(row["t_send_ns"])
	end, okE := strictInt(row["t_terminal_ns"])
	valid := asString(row["execution_state"]) == "completed" &&
		capture != nil && len(capture) == 2 &&
		capture["streaming"] == true && asString(capture["source"]) == "decoded_delta" &&
		okS && okE && start >= 0 && start <= end && len(blocks) >= 2
	last := start
	channels := make([]string, 0, len(blocks))
	for i, blk := range blocks {
		if !valid {
			break
		}
		idx, okI := strictInt(blk["index"])
		ch := asString(blk["channel"])
		stamp, okT := strictInt(blk["monotonic_ns"])
		if !okI || idx != int64(i+1) || (ch != "content" && ch != "reasoning") ||
			!okT || stamp < last || stamp > end {
			valid = false
			break
		}
		channels = append(channels, ch)
		last = stamp
	}
	gaps := []float64{}
	var shape any
	if valid {
		gaps = make([]float64, 0, len(blocks)-1)
		for i := 0; i+1 < len(blocks); i++ {
			aNS, _ := strictInt(blocks[i]["monotonic_ns"])
			bNS, _ := strictInt(blocks[i+1]["monotonic_ns"])
			gaps = append(gaps, float64(bNS-aNS)/1e6)
		}
		if dig, err := canonicaljson.Digest(map[string]any{"capture": capture, "channels": channels}, true); err == nil {
			shape = dig
		}
	}
	stats := Distribution(gaps)
	statMap := make(map[string]any, len(blockStatistics))
	for _, s := range blockStatistics {
		statMap["within_request_"+s] = stats[s]
	}
	return map[string]any{"shape": shape, "gap_count": len(gaps), "statistics": statMap}
}

func blockKnown(proj map[string]any, stat string) bool {
	val := asMap(proj["statistics"])[stat]
	f, okF := strictFiniteFloat(val)
	cnt, okC := strictInt(proj["gap_count"])
	minCount := int64(1)
	if stat == "within_request_p95" {
		minCount = 20
	}
	sh, okS := proj["shape"].(string)
	return okF && f >= 0 && okC && cnt >= minCount && okS && len(sh) == 64
}

func blockGapPairReasons(stat string, assessments [2]map[string]any, cohorts [2][]map[string]any) []string {
	reasons := []string{}
	if assessments[0]["passed"] != true || assessments[1]["passed"] != true {
		reasons = append(reasons, "block_gap_overhead_not_qualified_on_both_sides")
	}
	if asString(assessments[0]["definition"]) != blockGapDefinition ||
		asString(assessments[1]["definition"]) != blockGapDefinition ||
		assessments[0]["tolerance_ms"] == nil ||
		!deepEqualJSON(assessments[0]["tolerance_ms"], assessments[1]["tolerance_ms"]) {
		reasons = append(reasons, "block_gap_overhead_contract_mismatch")
	}
	if len(cohorts[0]) != 1 || len(cohorts[1]) != 1 {
		return append(reasons, "block_gaps_require_one_request_per_case")
	}
	a, b := blockGapProjection(cohorts[0][0]), blockGapProjection(cohorts[1][0])
	if !blockKnown(a, stat) || !blockKnown(b, stat) ||
		!deepEqualJSON(a["shape"], b["shape"]) || !deepEqualJSON(a["gap_count"], b["gap_count"]) {
		reasons = append(reasons, "block_target_shape_or_statistic_unknown_or_different")
	}
	return reasons
}

func bundleTasks(td *TrialData) map[string]any {
	byID := map[string]map[string]any{}
	for _, c := range asMapSlice(td.Bundle["cases"]) {
		byID[asString(c["case_id"])] = c
	}
	selIDs := stringSlice(td.Selection["case_ids"])
	cases := make([]map[string]any, 0, len(selIDs))
	for _, cid := range selIDs {
		cases = append(cases, byID[cid])
	}
	return map[string]any{
		"cases":         cases,
		"answer_policy": td.Bundle["answer_policy"],
		"task_protocol": td.Bundle["task_protocol"],
	}
}

func pairedRequests(left, right *TrialData) []map[string]any {
	type caseOcc struct {
		caseID string
		occ    int
	}
	index := func(td *TrialData) map[caseOcc]map[string]any {
		counts := map[string]int{}
		out := map[caseOcc]map[string]any{}
		for _, req := range td.Requests {
			cid := asString(req["case_id"])
			o := counts[cid]
			counts[cid] = o + 1
			out[caseOcc{cid, o}] = req
		}
		return out
	}
	a, b := index(left), index(right)
	keySet := map[caseOcc]struct{}{}
	for k := range a {
		keySet[k] = struct{}{}
	}
	for k := range b {
		keySet[k] = struct{}{}
	}
	keys := make([]caseOcc, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(x, y caseOcc) int {
		if x.caseID != y.caseID {
			return strings.Compare(x.caseID, y.caseID)
		}
		return x.occ - y.occ
	})
	rows := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		ra, rb := a[k], b[k]
		var sA, sB, stA, stB any
		if ra != nil {
			sA, stA = ra["score"], ra["execution_state"]
		}
		if rb != nil {
			sB, stB = rb["score"], rb["execution_state"]
		}
		rows = append(rows, map[string]any{
			"case_id": k.caseID, "occurrence": k.occ,
			"left": sA, "right": sB, "execution_states": []any{stA, stB},
		})
	}
	return rows
}

func observedPerformance(left, right *TrialData, comparison map[string]any) []map[string]any {
	if pa, ok := comparison["performance_analysis"]; ok {
		return asMapSlice(asMap(pa)["differences"])
	}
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
	rows := []map[string]any{}
	for _, sk := range sortedK {
		gL, gR := idxL[sk], idxR[sk]
		if len(gL) != 1 || len(gR) != 1 {
			continue
		}
		a, b := gL[0], gR[0]
		if !deepEqualJSON(a["definition_version"], b["definition_version"]) ||
			!deepEqualJSON(a["source"], b["source"]) ||
			!deepEqualJSON(a["layer"], b["layer"]) ||
			!deepEqualJSON(a["unit"], b["unit"]) {
			continue
		}
		rows = append(rows, perfRow(
			allKeys[sk], a, b, false, []string{"performance_evidence_not_supplied"},
			map[string]any{"sample_counts": []any{a["sample_count"], b["sample_count"]}},
		))
	}
	return rows
}

func observedDifferences(left, right *TrialData, comparison map[string]any) (map[string]any, error) {
	tL, err := canonicaljson.MarshalCompact(bundleTasks(left))
	if err != nil {
		return nil, err
	}
	tR, err := canonicaljson.MarshalCompact(bundleTasks(right))
	if err != nil {
		return nil, err
	}
	taskMatch := bytes.Equal(tL, tR)
	cL, cR := asMap(left.Summary["counts"]), asMap(right.Summary["counts"])
	denomMatch := deepEqualJSON(cL["planned"], cR["planned"]) &&
		deepEqualJSON(cL["valid_executed"], cR["valid_executed"])
	legacyV3 := asString(comparison["definition"]) == "phase2.v3"
	dL, dR := asMap(left.Run["definition_versions"]), asMap(right.Run["definition_versions"])
	toolMatch := legacyV3 || (isTruthy(left.Run["tool_version"]) && deepEqualJSON(left.Run["tool_version"], right.Run["tool_version"]))
	measurement := deepEqualJSON(dL["measurement"], dR["measurement"])
	scoring := deepEqualJSON(dL["scoring"], dR["scoring"])
	if legacyV3 {
		scoring = scoring && deepEqualJSON(left.Selection["scorer_sha256"], right.Selection["scorer_sha256"])
		_, hasImplL := left.Run["implementation_identity"]
		_, hasImplR := right.Run["implementation_identity"]
		if hasImplL || hasImplR {
			scoped := map[string]bool{}
			for _, c := range asMapSlice(comparison["conditions"]) {
				scoped[asString(c["field"])] = asString(c["status"]) == "same"
			}
			measurement = measurement && scoped["run.implementation_identity.measurement"]
			scoring = scoring && scoped["run.implementation_identity.scoring"]
		}
	}
	protoMatch := true
	condDiffs := []map[string]any{}
	for _, c := range asMapSlice(comparison["conditions"]) {
		if asString(c["field"]) == "task_protocol" && asString(c["status"]) != "same" {
			protoMatch = false
		}
		if asString(c["status"]) != "same" {
			condDiffs = append(condDiffs, c)
		}
	}
	complete := asString(left.Summary["completeness"]) == "complete" &&
		asString(right.Summary["completeness"]) == "complete"
	compL, compR := asMap(left.Summary["completion_rate"])["value"], asMap(right.Summary["completion_rate"])["value"]
	compOK := taskMatch && protoMatch && toolMatch && measurement && denomMatch && compL != nil && compR != nil
	qualOK := taskMatch && protoMatch && toolMatch && scoring && denomMatch && complete
	var compDiff any
	if compOK {
		compDiff = subScalar(compR, compL)
	}
	reasons := []string{}
	addReason := func(name string, ok bool) {
		if !ok {
			reasons = append(reasons, name)
		}
	}
	addReason("task_content_mismatch", taskMatch)
	addReason("task_protocol_mismatch", protoMatch)
	addReason("denominator_mismatch", denomMatch)
	if !legacyV3 {
		addReason("tool_version_mismatch", toolMatch)
	}
	addReason("measurement_definition_mismatch", measurement)
	addReason("scoring_identity_mismatch", scoring)
	addReason("quality_incomplete", complete)

	return map[string]any{
		"scope": "observed_samples_only_no_causal_attribution",
		"sample_scope": []map[string]any{
			{
				"run_id": left.Run["run_id"], "case_ids": left.Selection["case_ids"],
				"counts": left.Summary["counts"], "completeness": left.Summary["completeness"],
			},
			{
				"run_id": right.Run["run_id"], "case_ids": right.Selection["case_ids"],
				"counts": right.Summary["counts"], "completeness": right.Summary["completeness"],
			},
		},
		"condition_differences": condDiffs,
		"completion_rate":       map[string]any{"left": compL, "right": compR, "difference": compDiff},
		"quality":               qualityDifferences(left, right, qualOK),
		"per_case":              pairedRequests(left, right),
		"performance":           observedPerformance(left, right, comparison),
		"reasons":               reasons,
		"performance_requires_existing_metric_qualification": true,
	}, nil
}
