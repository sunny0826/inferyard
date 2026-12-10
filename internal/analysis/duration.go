package analysis

import "inferyard/internal/evidence"

// SummarizeWindows builds send-time duration window cohorts matching run_projection.summarize_windows.
func SummarizeWindows(protocol map[string]any, caseOrder []string, startNS int64, requests []map[string]any) (map[string]any, error) {
	wSec, _ := strictFiniteFloat(protocol["window_seconds"])
	dSec, _ := strictFiniteFloat(protocol["duration_seconds"])
	width := int64(wSec * 1e9)
	dur := int64(dSec * 1e9)
	if width <= 0 || dur <= 0 || len(caseOrder) == 0 {
		return nil, evidence.NewEvidenceError("invalid_duration_window")
	}
	if hasDupStrings(caseOrder) {
		return nil, evidence.NewEvidenceError("duplicate_duration_probe")
	}
	caseSet := make(map[string]bool, len(caseOrder))
	for _, cid := range caseOrder {
		caseSet[cid] = true
	}
	reqIDs := map[any]bool{}
	for _, r := range requests {
		if reqIDs[r["request_id"]] {
			return nil, evidence.NewEvidenceError("duplicate_duration_attempt")
		}
		reqIDs[r["request_id"]] = true
		if !caseSet[asString(r["case_id"])] {
			return nil, evidence.NewEvidenceError("unknown_duration_probe")
		}
	}
	minComp, _ := strictInt(protocol["min_completed_per_case_per_window"])
	windows := []map[string]any{}
	baseline := map[string]any{}
	idx := 0
	for left := startNS; left < startNS+dur; left += width {
		right := left + width
		if right > startNS+dur {
			right = startNS + dur
		}
		groups := make([]map[string]any, 0, len(caseOrder))
		for _, cid := range caseOrder {
			groups = append(groups, summarizeCaseWindow(cid, idx, left, right, minComp, requests, baseline))
		}
		windows = append(windows, map[string]any{
			"index":      idx,
			"start_ns":   left,
			"end_ns":     right,
			"full_width": right-left == width,
			"cases":      groups,
		})
		idx++
	}
	return map[string]any{
		"windows":           windows,
		"independent_cases": len(caseOrder),
		"limitations": []string{
			"repeated_probes_are_not_independent_cases",
			"send_time_cohorts_include_full_cross_window_latency",
			"observed_latency_drift_is_not_causal_throttling_evidence",
		},
	}, nil
}

func summarizeCaseWindow(
	cid string, idx int, left, right, minComp int64,
	requests []map[string]any, baseline map[string]any,
) map[string]any {
	cands, rows, completed := 0, 0, make([]map[string]any, 0)
	execStates := map[string]any{}
	failed, validExec, crossBoundary := 0, 0, 0
	for _, r := range requests {
		if asString(r["case_id"]) != cid {
			continue
		}
		tSend, okS := strictInt(r["t_send_ns"])
		if !okS || tSend < left || tSend >= right {
			continue
		}
		cands++
		st := asString(r["execution_state"])
		prev, _ := execStates[st].(int)
		execStates[st] = prev + 1
		if st == "failed" {
			failed++
			validExec++
		} else if st == "completed" {
			validExec++
		}
		tTerm, okT := strictInt(r["t_terminal_ns"])
		if okT && tSend <= tTerm {
			rows++
			if st == "completed" {
				completed = append(completed, r)
				if tTerm > right {
					crossBoundary++
				}
			}
		}
	}
	enough := int64(len(completed)) >= minComp
	var latency any
	if enough {
		durs := make([]any, len(completed))
		for i, r := range completed {
			tSend, _ := strictInt(r["t_send_ns"])
			tTerm, _ := strictInt(r["t_terminal_ns"])
			durs[i] = tTerm - tSend
		}
		latency = pythonMedian(durs)
	}
	if idx == 0 {
		baseline[cid] = latency
	}
	ref := baseline[cid]
	var driftRatio, diffNS any
	if latency != nil && isTruthy(ref) {
		lf, _ := strictFiniteFloat(latency)
		rf, _ := strictFiniteFloat(ref)
		driftRatio = lf/rf - 1.0
	}
	if latency != nil && ref != nil {
		diffNS = subScalar(latency, ref)
	}
	var missReason any
	if !enough {
		missReason = "insufficient_completed_per_case"
	} else if !isTruthy(ref) {
		missReason = "initial_window_baseline_unavailable"
	}
	return map[string]any{
		"case_id":                      cid,
		"started":                      cands,
		"completed_in_send_cohort":     len(completed),
		"unfinished_or_invalid_timing": cands - rows,
		"cross_boundary_completed":     crossBoundary,
		"failed":                       failed,
		"valid_executed":               validExec,
		"execution_states":             execStates,
		"median_latency_ns":            latency,
		"baseline_latency_ns":          ref,
		"latency_drift_ratio":          driftRatio,
		"latency_difference_ns":        diffNS,
		"missing_reason":               missReason,
	}
}

// DurationSummary reduces duration_started / duration_closed events matching run_projection.duration_summary.
func DurationSummary(protocol map[string]any, order []string, events, requests []map[string]any) (map[string]any, error) {
	var starts, ends, admissions []map[string]any
	for _, e := range events {
		switch asString(e["event_type"]) {
		case "duration_started":
			starts = append(starts, e)
		case "duration_closed":
			ends = append(ends, e)
		case "request_started":
			if asString(e["phase"]) == "formal" {
				admissions = append(admissions, e)
			}
		}
	}
	if len(starts) > 1 || len(ends) > 1 || (len(ends) > 0 && len(starts) == 0) || (len(admissions) > 0 && len(starts) == 0) {
		return nil, evidence.NewEvidenceError("invalid_duration_window_sequence")
	}
	if len(starts) == 0 {
		return map[string]any{
			"window_completed": false,
			"reason":           "window_not_started",
			"windows":          []map[string]any{},
		}, nil
	}
	startEv := starts[0]
	startData := asMap(startEv["data"])
	left, _ := strictInt(startData["start_ns"])
	dSec, _ := strictFiniteFloat(protocol["duration_seconds"])
	drainSec, _ := strictFiniteFloat(protocol["drain_timeout_seconds"])
	deadline := left + int64(dSec*1e9)
	drain := deadline + int64(drainSec*1e9)
	startMono, _ := strictInt(startEv["monotonic_ns"])
	admDeadline, _ := strictInt(startData["admission_deadline_ns"])
	drainDeadline, _ := strictInt(startData["drain_deadline_ns"])
	reqLimit, _ := strictInt(startData["request_limit"])
	protoMaxReq, _ := strictInt(protocol["max_requests"])
	if startMono != left || admDeadline != deadline || drainDeadline != drain || reqLimit != protoMaxReq {
		return nil, evidence.NewEvidenceError("duration_window_differs_from_protocol")
	}
	if int64(len(admissions)) > protoMaxReq {
		return nil, evidence.NewEvidenceError("duration_request_limit_exceeded")
	}
	startSeq, _ := strictInt(startEv["seq"])
	for _, e := range admissions {
		seq, _ := strictInt(e["seq"])
		mono, _ := strictInt(e["monotonic_ns"])
		if seq <= startSeq || mono < left || mono >= deadline {
			return nil, evidence.NewEvidenceError("duration_admission_outside_window")
		}
	}
	winSum, err := SummarizeWindows(protocol, order, left, requests)
	if err != nil {
		return nil, err
	}
	result := map[string]any{}
	for k, v := range startData {
		result[k] = normalizeScalar(v)
	}
	result["admitted_requests"] = len(admissions)
	result["window_completed"] = false
	result["reason"] = "window_close_missing"
	for k, v := range winSum {
		result[k] = v
	}
	wins := asMapSlice(result["windows"])
	covComplete := len(wins) > 0
	for _, w := range wins {
		for _, c := range asMapSlice(w["cases"]) {
			if c["median_latency_ns"] == nil {
				covComplete = false
				break
			}
		}
	}
	result["probe_coverage_complete"] = covComplete
	if len(ends) == 0 {
		return result, nil
	}
	return applyDurationClose(result, ends[0], startSeq, deadline, drain, admissions, events, requests)
}

func applyDurationClose(
	result, endEv map[string]any,
	startSeq, deadline, drain int64,
	admissions, events, requests []map[string]any,
) (map[string]any, error) {
	endData := asMap(endEv["data"])
	endSeq, _ := strictInt(endEv["seq"])
	endMono, _ := strictInt(endEv["monotonic_ns"])
	closedNS, _ := strictInt(endData["closed_ns"])
	retReqs, _ := strictInt(endData["returned_requests"])
	compReqs, _ := strictInt(endData["completed_requests"])
	if endSeq <= startSeq || closedNS != endMono || retReqs > int64(len(admissions)) || compReqs > retReqs {
		return nil, evidence.NewEvidenceError("invalid_duration_close")
	}
	for _, e := range admissions {
		if seq, _ := strictInt(e["seq"]); seq >= endSeq {
			return nil, evidence.NewEvidenceError("invalid_duration_close")
		}
	}
	reason := asString(endData["reason"])
	result["reason"] = reason
	result["closed_ns"] = closedNS
	if reason == "duration_elapsed" {
		keys := make(map[any]bool, len(admissions))
		for _, e := range admissions {
			keys[e["request_id"]] = true
		}
		for _, e := range events {
			if seq, _ := strictInt(e["seq"]); keys[e["request_id"]] && seq >= endSeq {
				return nil, evidence.NewEvidenceError("duration_response_after_close")
			}
		}
		actualCompleted := int64(0)
		allValid := true
		for _, r := range requests {
			st := asString(r["execution_state"])
			if st == "completed" {
				actualCompleted++
			} else if st != "failed" {
				allValid = false
			}
		}
		if closedNS < deadline || closedNS > drain || retReqs != int64(len(admissions)) || compReqs != actualCompleted || !allValid {
			return nil, evidence.NewEvidenceError("duration_success_without_complete_window")
		}
		result["window_completed"] = true
	}
	return result, nil
}
