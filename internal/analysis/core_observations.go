package analysis

import (
	"fmt"
	"sort"
)

// ExecutionObservations appends R01-R04 observations for one category.
func ExecutionObservations(output *Observations, rows []map[string]any, category string) {
	valid := make([]map[string]any, 0, len(rows))
	completed := 0
	budgetExhausted := 0
	failures := map[string]int{}
	for _, r := range rows {
		state := asString(r["execution_state"])
		if state != "completed" && state != "failed" {
			continue
		}
		valid = append(valid, r)
		if isTruthy(r["budget_exhausted"]) {
			budgetExhausted++
		}
		if state == "completed" {
			completed++
		} else {
			errCat := asString(r["error_category"])
			if errCat == "" {
				errCat = "unknown"
			}
			failures[errCat]++
		}
	}
	den := len(valid)
	excl := len(rows) - den

	type rateSpec struct {
		code string
		stat string
		num  int
		err  string
	}
	rates := []rateSpec{
		{"R01", "completion_rate", completed, ""},
		{"R02", "timeout_rate", failures["total_timeout"], ""},
		{"R04", "output_budget_exhaustion_rate", budgetExhausted, ""},
	}
	if len(failures) == 0 {
		rates = append(rates, rateSpec{"R03", "failure_type_rate", 0, "none_observed"})
	} else {
		errKeys := make([]string, 0, len(failures))
		for k := range failures {
			errKeys = append(errKeys, k)
		}
		sort.Strings(errKeys)
		for _, k := range errKeys {
			rates = append(rates, rateSpec{"R03", "failure_type_rate", failures[k], k})
		}
	}
	for _, rs := range rates {
		var val any
		if den > 0 {
			val = float64(rs.num) / float64(den)
		}
		output.Add(rs.code, rs.stat, val, ObservationOpts{
			Category:      category,
			ErrorCategory: rs.err,
			Count:         den,
			Excluded:      excl,
			Numerator:     intPtr(rs.num),
			Denominator:   intPtr(den),
			Reason:        "zero_denominator",
		})
	}
}

// QualityObservations appends Q01-Q08 observations for one category.
func QualityObservations(output *Observations, cases, rows []map[string]any, category string) error {
	if category == "svg" {
		return nil
	}
	if category == "performance" {
		output.Add("Q01", "whole_case_pass_rate", nil, ObservationOpts{
			Category:      category,
			Reason:        "performance_task_without_quality_score",
			NotApplicable: true,
		})
		return nil
	}
	quality, err := SummarizeQuality(cases, rows, output.Complete)
	if err != nil {
		return err
	}
	valid := 0
	for _, r := range rows {
		state := asString(r["execution_state"])
		if state == "completed" || state == "failed" {
			valid++
		}
	}
	q01Groups := asMap(quality["Q01"])
	type qRate struct {
		code string
		rate map[string]any
	}
	rates := []qRate{{"Q01", asMap(asMap(q01Groups[category])["rate"])}}
	switch category {
	case "instruction":
		rates = append(rates, qRate{"Q02", asMap(quality["Q02"])})
	case "extraction", "structured":
		for _, c := range []string{"Q03", "Q04", "Q05"} {
			rates = append(rates, qRate{c, asMap(quality[c])})
		}
	case "qa":
		rates = append(rates, qRate{"Q06", asMap(quality["Q06"])})
	case "math":
		rates = append(rates, qRate{"Q07", asMap(quality["Q07"])})
	}
	qLimits := map[string][]string{
		"Q02": {"denominator_is_constraints"},
		"Q05": {"denominator_is_frozen_fields"},
	}
	for _, qr := range rates {
		num, _ := strictInt(qr.rate["numerator"])
		den, _ := strictInt(qr.rate["denominator"])
		output.Add(qr.code, "pass_rate", qr.rate["value"], ObservationOpts{
			Category:    category,
			Count:       valid,
			Excluded:    len(rows) - valid,
			Numerator:   intPtr(int(num)),
			Denominator: intPtr(int(den)),
			Reason:      asString(qr.rate["reason"]),
			Limits:      qLimits[qr.code],
		})
	}
	if category == "classification" {
		m := asMap(quality["Q08"])
		sc, _ := strictInt(m["sample_count"])
		output.Add("Q08", "macro_f1", m["value"], ObservationOpts{
			Category: category,
			Count:    int(sc),
			Excluded: len(rows) - valid,
			Reason:   asString(m["reason"]),
			Limits:   []string{"fixed_labels_zero_division_zero", "confusion_matrix_in_quality_summary"},
		})
	}
	return nil
}

// TimingObservations appends per-request and category-distribution L01-L07 observations.
func TimingObservations(output *Observations, rows []map[string]any, category string) {
	type timedRow struct {
		row     map[string]any
		metrics map[string]any
	}
	timings := make([]timedRow, 0, len(rows))
	for _, r := range rows {
		if isTruthy(r["request_id"]) {
			timings = append(timings, timedRow{row: r, metrics: RequestTiming(r)})
		}
	}
	codeLimits := map[string][]string{
		"L06": {"uncached_prompt_tokens", "engine_prompt_time_includes_first_sampling"},
		"L07": {"first_token_excluded", "engine_samples_include_reasoning_and_special_tokens"},
	}
	for _, tr := range timings {
		row := tr.row
		success := asString(row["execution_state"]) == "completed"
		var interval *[2]int64
		if row["t_send_ns"] != nil && row["t_terminal_ns"] != nil {
			s, okS := strictInt(row["t_send_ns"])
			e, okE := strictInt(row["t_terminal_ns"])
			if okS && okE {
				iv := [2]int64{s, e}
				interval = &iv
			}
		}
		reqID := asString(row["request_id"])
		for _, code := range timingCodes {
			metric := asMap(tr.metrics[code])
			diag := !success && (code == "L01" || code == "L02")
			var val any
			if success || diag {
				val = metric["value"]
			}
			src := "client_monotonic_events"
			if code == "L04" {
				src = "endpoint.usage/completion_tokens_over_e2e"
			} else if code == "L06" || code == "L07" {
				src = asString(metric["source"])
			}
			stat := "request_value"
			if diag {
				stat = "failed_first_event"
			}
			reason := "request_not_completed"
			if success || diag {
				reason = asString(metric["reason"])
			}
			var iv *[2]int64
			if code != "L06" && code != "L07" {
				iv = interval
			}
			limits := codeLimits[code]
			if diag {
				limits = []string{"diagnostic_not_completion_distribution"}
			}
			count := 0
			if val != nil {
				count = 1
			}
			output.Add(code, stat, val, ObservationOpts{
				Category:   category,
				RequestID:  reqID,
				Count:      count,
				Reason:     reason,
				Source:     src,
				Comparison: boolPtr(success),
				Interval:   iv,
				Limits:     limits,
			})
		}
		block := asMap(tr.metrics["L05"])
		stats := asMap(block["distribution"])
		sc, _ := strictInt(stats["sample_count"])
		for _, stat := range distStats {
			reason := ""
			if !success {
				reason = "request_not_completed"
			} else if br := asString(block["reason"]); br != "" {
				reason = br
			} else if stat == "p95" {
				reason = asString(stats["p95_reason"])
			}
			var val any
			if success {
				val = stats[stat]
			}
			output.Add("L05", "within_request_"+stat, val, ObservationOpts{
				Category:  category,
				RequestID: reqID,
				Count:     int(sc),
				Reason:    reason,
				Interval:  interval,
				Source:    "decoded_delta_arrivals",
				Limits:    l05Limits,
			})
		}
	}
	for _, code := range timingCodes {
		values := []float64{}
		missing := map[string]int{}
		for _, tr := range timings {
			if asString(tr.row["execution_state"]) != "completed" {
				continue
			}
			m := asMap(tr.metrics[code])
			if m["value"] != nil {
				if f, ok := strictFiniteFloat(m["value"]); ok {
					values = append(values, f)
				}
			}
			if r := asString(m["reason"]); r != "" {
				missing[r]++
			}
		}
		stats := Distribution(values)
		missKeys := make([]string, 0, len(missing))
		for k := range missing {
			missKeys = append(missKeys, k)
		}
		sort.Strings(missKeys)
		baseLimits := make([]string, 0, 1+len(missKeys))
		baseLimits = append(baseLimits, "nearest_rank.phase2.v1")
		for _, k := range missKeys {
			baseLimits = append(baseLimits, fmt.Sprintf("missing:%s:%d", k, missing[k]))
		}
		exploratory := asBool(stats["p95_exploratory"])
		for _, stat := range distStats {
			reason := "no_valid_completed_samples"
			if stat == "p95" && len(values) < 20 {
				reason = "insufficient_samples"
			}
			limits := make([]string, len(baseLimits), len(baseLimits)+1)
			copy(limits, baseLimits)
			if stat == "p95" && exploratory {
				limits = append(limits, "exploratory_p95")
			}
			output.Add(code, stat, stats[stat], ObservationOpts{
				Category: category,
				Count:    len(values),
				Excluded: len(rows) - len(values),
				Reason:   reason,
				Limits:   limits,
			})
		}
	}
}

// BuildObservations reduces R01-R04, Q01-Q08, and L01-L07 observations matching
// inferyard.analysis.observations.build_observations.
func BuildObservations(
	run map[string]any,
	workloadID string,
	cases, requests, evidence []map[string]any,
	complete, repeated bool,
) ([]map[string]any, error) {
	output, err := NewObservations(run, workloadID, evidence, complete)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]map[string]any, len(cases))
	for _, c := range cases {
		byID[asString(c["case_id"])] = c
	}
	catSet := map[string]struct{}{}
	for _, r := range requests {
		catSet[asString(r["category"])] = struct{}{}
	}
	categories := make([]string, 0, len(catSet))
	for cat := range catSet {
		categories = append(categories, cat)
	}
	sort.Strings(categories)

	for _, category := range categories {
		rows := make([]map[string]any, 0)
		for _, r := range requests {
			if asString(r["category"]) == category {
				rows = append(rows, r)
			}
		}
		ExecutionObservations(output, rows, category)
		if !repeated {
			catCases := make([]map[string]any, len(rows))
			for i, r := range rows {
				catCases[i] = byID[asString(r["case_id"])]
			}
			if err := QualityObservations(output, catCases, rows, category); err != nil {
				return nil, err
			}
		}
		TimingObservations(output, rows, category)
	}
	if repeated {
		for _, item := range output.Items {
			lims := item["limitations"].([]string)
			item["limitations"] = append(lims, "repeated_probes_not_independent_cases")
		}
	}
	return output.Items, nil
}
