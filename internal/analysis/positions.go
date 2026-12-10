package analysis

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

var posLimits = []string{
	"variants_are_not_independent_questions",
	"position_is_character_midpoint_in_frozen_body",
	"no_long_context_comprehension_generalization",
	"comparison_gate_pending",
}

// PositionPattern computes evidence midpoint fractions and front/middle/back buckets.
func PositionPattern(record map[string]any) ([]float64, []string) {
	bodyStart, _ := strictInt(record["body_start"])
	bodyEnd, _ := strictInt(record["body_end"])
	size := float64(bodyEnd - bodyStart)
	spans := asMapSlice(record["evidence_spans"])
	fractions := make([]float64, len(spans))
	positions := make([]string, len(spans))
	for i, s := range spans {
		st, _ := strictInt(s["start"])
		en, _ := strictInt(s["end"])
		f := (float64(st+en)/2.0 - float64(bodyStart)) / size
		fractions[i] = f
		switch {
		case f < 1.0/3.0:
			positions[i] = "front"
		case f < 2.0/3.0:
			positions[i] = "middle"
		default:
			positions[i] = "back"
		}
	}
	return fractions, positions
}

// PositionSummary produces X02 position-family summaries and observations when purpose == "position".
func PositionSummary(
	run, workload map[string]any,
	requests []map[string]any,
	counts map[string]map[string]any,
	evidence []map[string]any,
	complete bool,
) (map[string]any, []map[string]any, error) {
	if asString(workload["purpose"]) != "position" {
		return nil, []map[string]any{}, nil
	}
	posCases := asMapSlice(workload["position_cases"])
	records := make(map[string]map[string]any, len(posCases))
	families := map[string]struct{}{}
	for _, r := range posCases {
		records[asString(r["case_id"])] = r
		families[asString(r["family_id"])] = struct{}{}
	}
	output, err := NewObservations(run, asString(workload["workload_id"]), evidence, complete)
	if err != nil {
		return nil, nil, err
	}
	type posKey struct {
		family    string
		task      string
		hasActual bool
		actual    int64
		posJoined string
		category  string
	}
	type posGroup struct {
		positions []string
		rows      []map[string]any
	}
	groups := map[posKey]*posGroup{}
	variants := make([]map[string]any, 0, len(requests))

	for _, row := range requests {
		cid := asString(row["case_id"])
		rec := records[cid]
		var actual any
		pk := posKey{
			family:   asString(rec["family_id"]),
			task:     asString(rec["task_kind"]),
			category: asString(row["category"]),
		}
		if entry, ok := counts[cid]; ok && entry["actual_input_tokens"] != nil {
			if n, okN := strictInt(entry["actual_input_tokens"]); okN {
				pk.hasActual = true
				pk.actual = n
				actual = n
			}
		}
		fractions, positions := PositionPattern(rec)
		pk.posJoined = strings.Join(positions, ",")
		grp, ok := groups[pk]
		if !ok {
			grp = &posGroup{positions: positions}
			groups[pk] = grp
		}
		grp.rows = append(grp.rows, row)
		fracAny := make([]any, len(fractions))
		for i, f := range fractions {
			fracAny[i] = f
		}
		variants = append(variants, map[string]any{
			"case_id":             cid,
			"family_id":           pk.family,
			"prompt_sha256":       rec["prompt_sha256"],
			"actual_input_tokens": actual,
			"position_fractions":  fracAny,
			"positions":           positions,
		})
	}

	keys := make([]posKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b posKey) int {
		var actA, actB any
		if a.hasActual {
			actA = a.actual
		}
		if b.hasActual {
			actB = b.actual
		}
		reprA := pythonTupleRepr(a.family, a.task, actA, groups[a].positions, a.category)
		reprB := pythonTupleRepr(b.family, b.task, actB, groups[b].positions, b.category)
		return strings.Compare(reprA, reprB)
	})

	bins := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		grp := groups[k]
		valid := make([]map[string]any, 0, len(grp.rows))
		passed := 0
		unscorable := false
		for _, r := range grp.rows {
			st := asString(r["execution_state"])
			if st != "completed" && st != "failed" {
				continue
			}
			valid = append(valid, r)
			if st == "completed" {
				qs := asString(asMap(r["score"])["quality_state"])
				if qs == "pass" {
					passed++
				}
				if qs != "pass" && qs != "fail" {
					unscorable = true
				}
			}
		}
		known := complete && k.hasActual && len(valid) > 0 && !unscorable
		var val, actualOut any
		if known {
			val = float64(passed) / float64(len(valid))
		}
		if k.hasActual {
			actualOut = k.actual
		}
		posCopy := append([]string{}, grp.positions...)
		bins = append(bins, map[string]any{
			"family_id":           k.family,
			"task_kind":           k.task,
			"actual_input_tokens": actualOut,
			"positions":           posCopy,
			"category":            k.category,
			"correct":             passed,
			"valid_executed":      len(valid),
			"excluded":            len(grp.rows) - len(valid),
			"value":               val,
		})
		var numPtr, denPtr *int
		if known {
			numPtr = intPtr(passed)
			denPtr = intPtr(len(valid))
		}
		tokStr := "None"
		if k.hasActual {
			tokStr = strconv.FormatInt(k.actual, 10)
		}
		output.Add("X02", "position_family_quality_rate", val, ObservationOpts{
			Category:    k.category,
			Count:       len(valid),
			Numerator:   numPtr,
			Denominator: denPtr,
			Excluded:    len(grp.rows) - len(valid),
			Reason:      "incomplete_unscorable_or_unknown_input_length",
			Comparison:  boolPtr(false),
			Limits:      posLimits,
			Source:      fmt.Sprintf("position_case_ledger:family=%s:kind=%s:tokens=%s:positions=%s", k.family, k.task, tokStr, k.posJoined),
		})
	}
	return map[string]any{
		"family_count":  len(families),
		"variant_count": len(records),
		"variants":      variants,
		"bins":          bins,
		"limitations":   append([]string{}, posLimits...),
	}, output.Items, nil
}
