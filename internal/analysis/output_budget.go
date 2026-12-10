package analysis

import (
	"fmt"
	"sort"
)

// FixedOutputMode is the workload output_mode enabling strict fixed-length accounting.
const FixedOutputMode = "strict_fixed_length"

var (
	naturalOutputLimits = []string{
		"natural_stop_protocol",
		"early_eos_is_not_execution_failure",
		"token_scope_and_performance_comparison_pending",
	}
	strictOutputLimits = []string{
		"strict_fixed_length_protocol",
		"target_equals_frozen_output_budget",
		"sampled_completion_tokens_not_visible_text_tokens",
		"performance_comparison_pending",
	}
)

// FixedOutputEnabled reports whether workload enables strict_fixed_length mode.
func FixedOutputEnabled(workload map[string]any) bool {
	return asString(workload["output_mode"]) == FixedOutputMode
}

func knownCompletion(row map[string]any) bool {
	return IsNonNegInt(row["completion_tokens"]) &&
		asString(row["token_source"]) == "endpoint.usage" &&
		asString(row["token_scope"]) == "completion_tokens"
}

// TargetRate computes the strict fixed-length target completion rate matching output_budget.target_rate.
func TargetRate(rows []map[string]any, target int64, complete bool) map[string]any {
	valid := make([]map[string]any, 0, len(rows))
	known := true
	reached := 0
	for _, r := range rows {
		st := asString(r["execution_state"])
		if st != "completed" && st != "failed" {
			continue
		}
		valid = append(valid, r)
		if !knownCompletion(r) {
			known = false
		}
		if st == "completed" {
			tok, okTok := strictInt(r["completion_tokens"])
			if okTok && tok == target && asString(r["raw_finish_reason"]) == "length" {
				reached++
			}
		}
	}
	var val, num any
	if complete && len(valid) > 0 && known {
		val = float64(reached) / float64(len(valid))
	}
	if known {
		num = reached
	}
	return map[string]any{
		"value":       val,
		"count":       len(valid),
		"numerator":   num,
		"denominator": len(valid),
		"excluded":    len(rows) - len(valid),
		"reason":      "incomplete_or_terminal_output_count_unknown",
	}
}

// OutputBudgetObservations returns X03 output-budget observations for natural and strict protocols.
func OutputBudgetObservations(
	run, workload map[string]any,
	cases, requests, evidence []map[string]any,
	complete bool,
) ([]map[string]any, error) {
	output, err := NewObservations(run, asString(workload["workload_id"]), evidence, complete)
	if err != nil {
		return nil, err
	}
	strict := FixedOutputEnabled(workload)
	limits := append([]string{}, naturalOutputLimits...)
	if strict {
		limits = append([]string{}, strictOutputLimits...)
	} else if asString(asMap(workload["protocol"])["kind"]) == "duration" {
		limits = append(limits, "repeated_probes_not_independent_cases")
	}

	byID := make(map[string]map[string]any, len(cases))
	for _, c := range cases {
		byID[asString(c["case_id"])] = c
	}
	outBudget, _ := strictInt(workload["output_budget_tokens"])

	catSet := map[string]struct{}{}
	for _, r := range requests {
		catSet[asString(r["category"])] = struct{}{}
	}
	categories := make([]string, 0, len(catSet))
	for cat := range catSet {
		categories = append(categories, cat)
	}
	sort.Strings(categories)

	addX03 := func(stat string, value any, category string, opts ObservationOpts) {
		opts.Category = category
		opts.Comparison = boolPtr(false)
		opts.Limits = limits
		output.Add("X03", stat, value, opts)
	}

	for _, category := range categories {
		rows := make([]map[string]any, 0)
		valid := make([]map[string]any, 0)
		for _, r := range requests {
			if asString(r["category"]) != category {
				continue
			}
			rows = append(rows, r)
			st := asString(r["execution_state"])
			if st == "completed" || st == "failed" {
				valid = append(valid, r)
			}
		}
		den := len(valid)
		excl := len(rows) - den
		reasons := map[string]int{}
		exhausted := 0
		knownEnds := true
		for _, r := range valid {
			fr := asString(r["raw_finish_reason"])
			if fr == "" {
				fr = "unreported"
			}
			reasons[fr]++
			b, isBool := r["budget_exhausted"].(bool)
			if !isBool {
				knownEnds = false
			} else if b {
				exhausted++
			}
		}
		if len(reasons) == 0 {
			addX03("finish_reason_rate", nil, category, ObservationOpts{
				Count:       0,
				Numerator:   intPtr(0),
				Denominator: intPtr(0),
				Excluded:    excl,
				Reason:      "no_valid_executed_requests",
			})
		} else {
			rKeys := make([]string, 0, len(reasons))
			for k := range reasons {
				rKeys = append(rKeys, k)
			}
			sort.Strings(rKeys)
			for _, rk := range rKeys {
				cnt := reasons[rk]
				addX03("finish_reason_rate", float64(cnt)/float64(den), category, ObservationOpts{
					Count:       den,
					Numerator:   intPtr(cnt),
					Denominator: intPtr(den),
					Excluded:    excl,
					Source:      fmt.Sprintf("length_case_ledger:finish=%s", rk),
				})
			}
		}

		var exhVal any
		if den > 0 && knownEnds {
			exhVal = float64(exhausted) / float64(den)
		}
		var exhNum, exhDen *int
		if knownEnds {
			exhNum = intPtr(exhausted)
			exhDen = intPtr(den)
		}
		addX03("output_budget_exhaustion_rate", exhVal, category, ObservationOpts{
			Count:       den,
			Numerator:   exhNum,
			Denominator: exhDen,
			Excluded:    excl,
			Reason:      "terminal_budget_state_unknown",
		})

		if strict {
			tr := TargetRate(rows, outBudget, complete)
			var numPtr *int
			if tr["numerator"] != nil {
				numPtr = intPtr(tr["numerator"].(int))
			}
			addX03("strict_fixed_length_target_rate", tr["value"], category, ObservationOpts{
				Count:       tr["count"].(int),
				Numerator:   numPtr,
				Denominator: intPtr(tr["denominator"].(int)),
				Excluded:    tr["excluded"].(int),
				Reason:      asString(tr["reason"]),
			})
		} else {
			addX03("strict_fixed_length_target_rate", nil, category, ObservationOpts{
				Count:         0,
				Reason:        "strict_fixed_length_protocol_not_enabled",
				NotApplicable: true,
			})
		}

		for _, row := range rows {
			if row["request_id"] == nil {
				continue
			}
			reqID := asString(row["request_id"])
			st := asString(row["execution_state"])
			known := (st == "completed" || st == "failed") && knownCompletion(row)
			var actual any
			var actualInt int64
			if known {
				actualInt, _ = strictInt(row["completion_tokens"])
				actual = actualInt
			}
			var target any
			var targetInt int64
			hasTarget := false
			if strict {
				target = outBudget
				targetInt = outBudget
				hasTarget = true
			} else if rawTarget := asMap(byID[asString(row["case_id"])]["rules"])["output_target_tokens"]; rawTarget != nil {
				target = normalizeScalar(rawTarget)
				targetInt, _ = strictInt(rawTarget)
				hasTarget = true
			}
			knownCnt := 0
			if known {
				knownCnt = 1
			}
			addX03("actual_output_tokens", actual, category, ObservationOpts{
				RequestID: reqID,
				Unit:      "tokens",
				Count:     knownCnt,
				Reason:    "terminal_token_count_or_scope_unknown",
				Source:    "endpoint.usage:completion_tokens",
			})
			addX03("output_budget_tokens", outBudget, category, ObservationOpts{
				RequestID: reqID,
				Unit:      "tokens",
				Count:     1,
				Source:    "frozen_workload",
			})
			targetCnt := 0
			targetSrc := "frozen_case"
			if strict {
				targetSrc = "frozen_strict_workload"
			}
			if hasTarget {
				targetCnt = 1
			}
			addX03("declared_output_target_tokens", target, category, ObservationOpts{
				RequestID:     reqID,
				Unit:          "tokens",
				Count:         targetCnt,
				Reason:        "no_output_target_declared",
				NotApplicable: !hasTarget,
				Source:        targetSrc,
			})
			var reachedVal any
			reachedCnt := 0
			if known && hasTarget {
				reachedCnt = 1
				if actualInt >= targetInt {
					reachedVal = 1
				} else {
					reachedVal = 0
				}
			}
			reachedReason := "terminal_token_count_or_scope_unknown"
			if !hasTarget {
				reachedReason = "no_output_target_declared"
			}
			addX03("observed_target_reached", reachedVal, category, ObservationOpts{
				RequestID:     reqID,
				Unit:          "boolean",
				Count:         reachedCnt,
				Reason:        reachedReason,
				NotApplicable: !hasTarget,
			})
		}
	}
	return output.Items, nil
}
