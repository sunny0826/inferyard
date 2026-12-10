package analysis

import (
	"slices"
	"sort"
)

var nonQualityCategories = []string{"performance", "svg"}

type confusionKey struct {
	expected  string
	hasPred   bool
	predicted string
}

func expectedCounts(c map[string]any) (int, int) {
	cat := asString(c["category"])
	rules := asMap(c["rules"])
	if cat == "instruction" {
		n := sliceLen(rules["literal_contains"]) +
			sliceLen(rules["literal_forbidden"]) +
			sliceLen(rules["regex_matches"]) +
			sliceLen(rules["regex_forbidden"]) +
			sliceLen(rules["line_prefixes"]) +
			sliceLen(rules["line_suffixes"])
		if rules["nonempty_line_count"] != nil {
			n++
		}
		if rules["min_chars"] != nil {
			n++
		}
		if rules["max_chars"] != nil {
			n++
		}
		return n, 0
	}
	if cat == "extraction" || cat == "structured" {
		return 0, collectionLen(rules["fields"])
	}
	return 0, 0
}

func sliceLen(v any) int {
	switch s := v.(type) {
	case []any:
		return len(s)
	case []string:
		return len(s)
	case []map[string]any:
		return len(s)
	default:
		return 0
	}
}

func collectionLen(v any) int {
	if m, ok := v.(map[string]any); ok {
		return len(m)
	}
	return sliceLen(v)
}

func initGroupsAndLabels(cases []map[string]any) (map[string]map[string]any, []string) {
	groups := map[string]map[string]any{}
	allLabels := []string{}
	seenLabels := map[string]struct{}{}
	for _, c := range cases {
		cat := pythonStr(c["category"])
		if slices.Contains(nonQualityCategories, cat) {
			continue
		}
		if _, exists := groups[cat]; !exists {
			groups[cat] = map[string]any{"valid": 0, "passed": 0, "unscorable": 0, "excluded": 0}
		}
		if cat != "classification" {
			continue
		}
		labels, _ := toAnySlice(asMap(c["rules"])["labels"])
		for _, rawLabel := range labels {
			ls := pythonStr(rawLabel)
			if _, seen := seenLabels[ls]; !seen {
				seenLabels[ls] = struct{}{}
				allLabels = append(allLabels, ls)
			}
		}
	}
	return groups, allLabels
}

func extractValidScore(req map[string]any, cat string, group map[string]any) (map[string]any, bool, error) {
	var score map[string]any
	if asString(req["execution_state"]) == "completed" {
		if m, ok := req["score"].(map[string]any); ok {
			score = m
		}
	}
	if score != nil {
		if err := ValidateScoreDocument(score); err != nil {
			return nil, false, err
		}
		if asString(score["category"]) != cat {
			return nil, false, &ContractError{Field: "quality.score", Reason: "score category differs from frozen task"}
		}
	}
	if asString(req["execution_state"]) == "completed" && (score == nil || asString(score["quality_state"]) == "unscorable") {
		group["unscorable"] = group["unscorable"].(int) + 1
		return nil, false, nil
	}
	if score != nil && asString(score["quality_state"]) == "pass" {
		group["passed"] = group["passed"].(int) + 1
	}
	return score, true, nil
}

func accumulateScoreDetails(
	c, score map[string]any,
	counts map[string]int,
	confusion map[confusionKey]int,
	confusionOrder *[]confusionKey,
) error {
	cat := asString(c["category"])
	nCon, nFld := expectedCounts(c)
	counts["constraints"] += nCon
	counts["fields"] += nFld
	if score != nil {
		conRes := asMapSlice(score["constraint_results"])
		fldRes := asMapSlice(score["field_results"])
		if len(conRes) != nCon || len(fldRes) != nFld {
			return &ContractError{Field: "quality.score", Reason: "scored denominator differs from frozen task"}
		}
		for _, r := range conRes {
			if isTruthy(r["passed"]) {
				counts["constraints_passed"]++
			}
		}
		for _, r := range fldRes {
			if isTruthy(r["passed"]) {
				counts["fields_passed"]++
			}
		}
	}
	if cat == "structured" || cat == "extraction" {
		counts["structured"]++
		if score != nil {
			if isTruthy(score["json_parse_ok"]) {
				counts["parsed"]++
			}
			if score["json_parse_ok"] == nil {
				counts["parse_unknown"]++
			}
			if isTruthy(score["schema_ok"]) {
				counts["schema"]++
			}
		}
	}
	if cat == "classification" {
		rules := asMap(c["rules"])
		var pred any
		if score != nil {
			pred = score["predicted_label"]
		}
		labels, _ := toAnySlice(rules["labels"])
		if pred != nil {
			found := false
			for _, lbl := range labels {
				if deepEqualJSON(pred, lbl) {
					found = true
					break
				}
			}
			if !found {
				return &ContractError{Field: "quality.predicted_label", Reason: "invalid score label"}
			}
		}
		key := confusionKey{expected: asString(rules["expected"])}
		if pred != nil {
			key.hasPred = true
			key.predicted = asString(pred)
		}
		if _, exists := confusion[key]; !exists {
			*confusionOrder = append(*confusionOrder, key)
		}
		confusion[key]++
	}
	return nil
}

func classF1Row(label string, confusion map[confusionKey]int) map[string]any {
	tp := confusion[confusionKey{expected: label, hasPred: true, predicted: label}]
	fn, fp := 0, 0
	for k, n := range confusion {
		if k.expected == label && (!k.hasPred || k.predicted != label) {
			fn += n
		}
		if k.expected != label && k.hasPred && k.predicted == label {
			fp += n
		}
	}
	den := 2*tp + fp + fn
	f1 := 0.0
	if den > 0 {
		f1 = float64(2*tp) / float64(den)
	}
	return map[string]any{
		"label":   label,
		"support": tp + fn,
		"tp":      tp,
		"fp":      fp,
		"fn":      fn,
		"f1":      f1,
	}
}

func classificationSummary(
	allLabels []string,
	confusion map[confusionKey]int,
	confusionOrder []confusionKey,
	qualityComplete bool,
	reason string,
) map[string]any {
	classes := make([]map[string]any, len(allLabels))
	f1Sum := 0.0
	for i, lbl := range allLabels {
		row := classF1Row(lbl, confusion)
		classes[i] = row
		f1Sum += row["f1"].(float64)
	}
	total := 0
	confRows := make([]map[string]any, 0, len(confusionOrder))
	for _, k := range confusionOrder {
		n := confusion[k]
		total += n
		var pred any
		if k.hasPred {
			pred = k.predicted
		}
		confRows = append(confRows, map[string]any{
			"expected":  k.expected,
			"predicted": pred,
			"count":     n,
		})
	}
	hasSamples := len(classes) > 0 && total > 0
	var val, reasonOut any
	if hasSamples && qualityComplete {
		val = f1Sum / float64(len(classes))
	}
	if reason != "" {
		reasonOut = reason
	} else if !hasSamples {
		reasonOut = "no_classification_samples"
	}
	return map[string]any{
		"value":         val,
		"reason":        reasonOut,
		"sample_count":  total,
		"classes":       classes,
		"zero_division": 0,
		"confusion":     confRows,
	}
}

// SummarizeQuality reduces Q01-Q08 quality summaries matching inferyard.analysis.quality.summarize_quality.
func SummarizeQuality(cases, requests []map[string]any, complete bool) (map[string]any, error) {
	byID := make(map[string]map[string]any, len(cases))
	for _, c := range cases {
		byID[asString(c["case_id"])] = c
	}
	if len(byID) != len(cases) {
		return nil, &ContractError{Field: "quality.cases", Reason: "duplicate case_id"}
	}
	groups, allLabels := initGroupsAndLabels(cases)
	seen := map[string]struct{}{}
	counts := map[string]int{}
	confusion := map[confusionKey]int{}
	confusionOrder := []confusionKey{}
	qualityComplete := complete

	for _, req := range requests {
		cid := asString(req["case_id"])
		if _, dup := seen[cid]; dup {
			return nil, &ContractError{Field: "quality.requests", Reason: "duplicate case in a single trial"}
		}
		seen[cid] = struct{}{}
		c, ok := byID[cid]
		if !ok {
			return nil, &ContractError{Field: "quality.case_id", Reason: "unknown case"}
		}
		cat := asString(c["category"])
		if slices.Contains(nonQualityCategories, cat) {
			continue
		}
		group := groups[cat]
		state := asString(req["execution_state"])
		if state != "completed" && state != "failed" {
			group["excluded"] = group["excluded"].(int) + 1
			qualityComplete = false
			continue
		}
		group["valid"] = group["valid"].(int) + 1
		score, scorable, err := extractValidScore(req, cat, group)
		if err != nil {
			return nil, err
		}
		qualityComplete = qualityComplete && scorable
		if err := accumulateScoreDetails(c, score, counts, confusion, &confusionOrder); err != nil {
			return nil, err
		}
	}
	unseen := make([]string, 0)
	for cid := range byID {
		if _, ok := seen[cid]; !ok {
			unseen = append(unseen, cid)
		}
	}
	sort.Strings(unseen)
	for _, cid := range unseen {
		cat := asString(byID[cid]["category"])
		if !slices.Contains(nonQualityCategories, cat) {
			groups[cat]["excluded"] = groups[cat]["excluded"].(int) + 1
			qualityComplete = false
		}
	}

	reason := ""
	if !qualityComplete {
		reason = "incomplete_run"
	}
	q01 := make(map[string]any, len(groups))
	for cat, g := range groups {
		g["rate"] = Rate(g["passed"].(int), g["valid"].(int), g["excluded"].(int), reason)
		q01[cat] = g
	}
	q03Reason := reason
	if q03Reason == "" && counts["parse_unknown"] > 0 {
		q03Reason = "legacy_json_parse_result_unavailable"
	}
	q06 := Rate(0, 0, 0, "")
	if qa, ok := groups["qa"]; ok {
		q06 = asMap(qa["rate"])
	}
	q07 := Rate(0, 0, 0, "")
	if m, ok := groups["math"]; ok {
		q07 = asMap(m["rate"])
	}
	return map[string]any{
		"Q01": q01,
		"Q02": Rate(counts["constraints_passed"], counts["constraints"], 0, reason),
		"Q03": Rate(counts["parsed"], counts["structured"], 0, q03Reason),
		"Q04": Rate(counts["schema"], counts["structured"], 0, reason),
		"Q05": Rate(counts["fields_passed"], counts["fields"], 0, reason),
		"Q06": q06,
		"Q07": q07,
		"Q08": classificationSummary(allLabels, confusion, confusionOrder, qualityComplete, reason),
	}, nil
}
