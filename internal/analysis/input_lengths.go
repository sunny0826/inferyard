package analysis

import (
	"fmt"
	"slices"
	"strings"
)

// Token count source and token-budget inventory constants matching input_lengths.py and token_budgets.py.
const (
	TokenSource            = "apply-template+tokenize:add_special,parse_special"
	TokenBudgetsDefinition = "token-budgets.v2"
)

func entriesV2(value any) ([]map[string]any, error) {
	m, ok := value.(map[string]any)
	if !ok {
		return nil, &EvidenceError{Code: "invalid_artifact_version"}
	}
	def, ok := m["definition"].(string)
	if !ok {
		return nil, &EvidenceError{Code: "invalid_artifact_version"}
	}
	if def != TokenBudgetsDefinition {
		return nil, &UnsupportedFormatError{Artifact: "token-budgets", Found: def, Supported: []any{TokenBudgetsDefinition}}
	}
	entries, ok := sliceOfMaps(m["entries"])
	if len(m) != 2 || !ok {
		return nil, &EvidenceError{Code: "token_budget_definition_invalid"}
	}
	type pairKey struct {
		phase  string
		hasCID bool
		cid    string
	}
	seen := map[pairKey]struct{}{}
	for _, entry := range entries {
		if len(entry) != 3 {
			return nil, &EvidenceError{Code: "token_budget_entry_invalid"}
		}
		if _, ok := entry["budget"].(map[string]any); !ok {
			return nil, &EvidenceError{Code: "token_budget_entry_invalid"}
		}
		phase, okP := entry["phase"].(string)
		cid := entry["case_id"]
		if !okP || (phase != "probe" && phase != "warmup" && phase != "formal") {
			return nil, &EvidenceError{Code: "token_budget_entry_invalid"}
		}
		var pk pairKey
		pk.phase = phase
		if phase == "formal" {
			cs, okC := cid.(string)
			if !okC || cs == "" {
				return nil, &EvidenceError{Code: "token_budget_entry_invalid"}
			}
			pk.hasCID = true
			pk.cid = cs
		} else if cid != nil {
			return nil, &EvidenceError{Code: "token_budget_entry_invalid"}
		}
		if _, dup := seen[pk]; dup {
			return nil, &EvidenceError{Code: "token_budget_inventory_mismatch"}
		}
		seen[pk] = struct{}{}
	}
	return entries, nil
}

// FormalBudgets validates a token-budgets.v2 payload and extracts formal case budgets in selected order.
func FormalBudgets(value any, selected []string) ([]map[string]any, error) {
	entries, err := entriesV2(value)
	if err != nil {
		return nil, err
	}
	formal := make([]map[string]any, 0, len(selected))
	formalIDs := make([]string, 0, len(selected))
	for _, e := range entries {
		if asString(e["phase"]) == "formal" {
			formal = append(formal, asMap(e["budget"]))
			formalIDs = append(formalIDs, asString(e["case_id"]))
		}
	}
	if !slices.Equal(formalIDs, selected) {
		return nil, &EvidenceError{Code: "template_token_inventory_mismatch"}
	}
	return formal, nil
}

// BindTokenCounts binds verified template token counts to selected case IDs.
func BindTokenCounts(selected []string, budgets any, outputBudget int64, source ...string) (map[string]map[string]any, error) {
	if budgets == nil {
		return map[string]map[string]any{}, nil
	}
	src := TokenSource
	if len(source) > 0 {
		src = source[0]
	}
	formal, err := FormalBudgets(budgets, selected)
	if err != nil {
		return nil, err
	}
	result := map[string]map[string]any{}
	for i, cid := range selected {
		b := formal[i]
		if b == nil {
			return nil, &EvidenceError{Code: "invalid_template_token_record"}
		}
		inTok, okIn := strictInt(b["input_tokens"])
		outBud, okOut := strictInt(b["output_budget"])
		if asString(b["verification"]) == "verified" &&
			asString(b["source"]) == src &&
			okIn && inTok >= 0 &&
			okOut && outBud == outputBudget &&
			IsHex(b["template_prompt_sha256"], 64) {
			result[cid] = map[string]any{
				"actual_input_tokens":    inTok,
				"template_prompt_sha256": asString(b["template_prompt_sha256"]),
			}
		}
	}
	return result, nil
}

// InputLengthSummary produces X01 input-length cohort bins and observations.
func InputLengthSummary(
	run, workload map[string]any,
	requests []map[string]any,
	counts map[string]map[string]any,
	evidence []map[string]any,
	complete bool,
	resources []map[string]any,
	source ...string,
) (map[string]any, []map[string]any, error) {
	src := TokenSource
	if len(source) > 0 && source[0] != "" {
		src = source[0]
	}
	output, err := NewObservations(run, asString(workload["workload_id"]), evidence, complete)
	if err != nil {
		return nil, nil, err
	}
	repeated := asString(asMap(workload["protocol"])["kind"]) == "duration"
	limits := []string{
		"actual_template_token_cohorts_not_theoretical_context_limit",
		"acceptance_is_not_comprehension",
		"performance_comparison_pending",
	}
	if repeated {
		limits = append(limits, "repeated_probes_not_independent_cases")
	}
	type binKey struct {
		category  string
		hasActual bool
		actual    int64
	}
	groups := map[binKey][]map[string]any{}
	for _, row := range requests {
		var actual any
		bk := binKey{category: asString(row["category"])}
		if entry, ok := counts[asString(row["case_id"])]; ok && entry["actual_input_tokens"] != nil {
			if n, okN := strictInt(entry["actual_input_tokens"]); okN {
				bk.hasActual = true
				bk.actual = n
				actual = n
			}
		}
		groups[bk] = append(groups[bk], row)
		if row["request_id"] != nil {
			cnt := 0
			if actual != nil {
				cnt = 1
			}
			output.Add("X01", "actual_input_tokens", actual, ObservationOpts{
				Unit:       "tokens",
				RequestID:  asString(row["request_id"]),
				Category:   bk.category,
				Count:      cnt,
				Source:     src,
				Reason:     "verified_template_count_missing",
				Comparison: boolPtr(false),
				Limits:     limits,
			})
		}
	}

	keys := make([]binKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b binKey) int {
		var actA, actB any
		if a.hasActual {
			actA = a.actual
		}
		if b.hasActual {
			actB = b.actual
		}
		return strings.Compare(pythonTupleRepr(a.category, actA), pythonTupleRepr(b.category, actB))
	})

	bins := make([]map[string]any, 0, len(keys))
	outBudget := normalizeScalar(workload["output_budget_tokens"])
	inTarget := normalizeScalar(workload["input_target_tokens"])
	for _, k := range keys {
		rows := groups[k]
		valid := make([]map[string]any, 0, len(rows))
		completed := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			st := asString(r["execution_state"])
			if st == "completed" || st == "failed" {
				valid = append(valid, r)
				if st == "completed" {
					completed = append(completed, r)
				}
			}
		}
		isNonQual := slices.Contains(nonQualityCategories, k.category)
		unknownScores := 0
		passed := 0
		times := []float64{}
		for _, r := range completed {
			qs := asString(asMap(r["score"])["quality_state"])
			if !isNonQual && qs != "pass" && qs != "fail" {
				unknownScores++
			}
			if qs == "pass" {
				passed++
			}
			if r["t_terminal_ns"] != nil && r["t_send_ns"] != nil {
				s, okS := strictInt(r["t_send_ns"])
				e, okE := strictInt(r["t_terminal_ns"])
				if okS && okE {
					times = append(times, float64(e-s)/1e6)
				}
			}
		}
		observed := len(valid) > 0 && complete
		qualityKnown := observed && unknownScores == 0 && !isNonQual && !repeated
		var compRate, qualRate, planned, actualOut any
		if observed {
			compRate = float64(len(completed)) / float64(len(valid))
		}
		if qualityKnown {
			qualRate = float64(passed) / float64(len(valid))
		}
		if !repeated {
			planned = len(rows)
		}
		if k.hasActual {
			actualOut = k.actual
		}
		reqIDs := make([]any, len(rows))
		hashes := map[string]any{}
		for i, r := range rows {
			reqIDs[i] = r["request_id"]
			cid := asString(r["case_id"])
			if entry, ok := counts[cid]; ok {
				hashes[cid] = entry["template_prompt_sha256"]
			} else {
				hashes[cid] = nil
			}
		}
		excluded := len(rows) - len(valid)
		binRow := map[string]any{
			"category":                 k.category,
			"actual_input_tokens":      actualOut,
			"input_target_tokens":      inTarget,
			"output_budget_tokens":     outBudget,
			"planned":                  planned,
			"attempts":                 len(rows),
			"valid_executed":           len(valid),
			"completed":                len(completed),
			"failed":                   len(valid) - len(completed),
			"excluded":                 excluded,
			"unscorable_completed":     unknownScores,
			"completion_rate":          compRate,
			"quality_rate":             qualRate,
			"completed_latency_p50_ms": Distribution(times)["p50"],
			"request_ids":              reqIDs,
			"case_template_hashes":     hashes,
			"limitations":              limits,
			"resources":                ResourceCohort(rows, resources),
			"outcomes":                 OutcomeCohort(rows),
		}
		bins = append(bins, binRow)
		if !k.hasActual {
			continue
		}
		srcBin := fmt.Sprintf("length_case_ledger:input=%d:budget=%s", k.actual, pythonStr(outBudget))
		for _, spec := range []struct {
			stat string
			val  any
			num  int
		}{
			{"completion_rate", compRate, len(completed)},
			{"quality_rate", qualRate, passed},
		} {
			var numPtr, denPtr *int
			if spec.val != nil {
				numPtr = intPtr(spec.num)
				denPtr = intPtr(len(valid))
			}
			output.Add("X01", spec.stat, spec.val, ObservationOpts{
				Category:    k.category,
				Count:       len(valid),
				Numerator:   numPtr,
				Denominator: denPtr,
				Excluded:    excluded,
				Comparison:  boolPtr(false),
				Limits:      limits,
				Reason:      "incomplete_or_unscorable_length_cohort",
				Source:      srcBin,
			})
		}
	}
	return map[string]any{"bins": bins, "limitations": limits}, output.Items, nil
}

// CheckInputTarget verifies observed template token counts against workload input_target_tokens.
func CheckInputTarget(workload map[string]any, selected []string, counts map[string]map[string]any) map[string]any {
	target := normalizeScalar(workload["input_target_tokens"])
	tolerance := int64(0)
	if tol, ok := strictInt(workload["input_tolerance_tokens"]); ok {
		tolerance = tol
	}
	if target == nil {
		return map[string]any{
			"status":           "not_requested",
			"target_tokens":    nil,
			"tolerance_tokens": tolerance,
			"cases":            []map[string]any{},
		}
	}
	targetInt, _ := strictInt(target)
	cases := make([]map[string]any, 0, len(selected))
	hasUnverified := false
	hasMismatch := false
	for _, cid := range selected {
		var actual any
		status := "unverified"
		if entry, ok := counts[cid]; ok && entry["actual_input_tokens"] != nil {
			if n, okN := strictInt(entry["actual_input_tokens"]); okN {
				actual = n
				diff := n - targetInt
				if diff < 0 {
					diff = -diff
				}
				if diff <= tolerance {
					status = "matched"
				} else {
					status = "mismatch"
				}
			}
		}
		if status == "unverified" {
			hasUnverified = true
		} else if status == "mismatch" {
			hasMismatch = true
		}
		cases = append(cases, map[string]any{
			"case_id":             cid,
			"actual_input_tokens": actual,
			"status":              status,
		})
	}
	overall := "matched"
	if hasUnverified {
		overall = "unverified"
	} else if hasMismatch {
		overall = "mismatch"
	}
	return map[string]any{
		"status":           overall,
		"target_tokens":    target,
		"tolerance_tokens": tolerance,
		"cases":            cases,
	}
}
