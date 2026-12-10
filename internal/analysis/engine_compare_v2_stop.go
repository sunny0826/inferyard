package analysis

type stopEvidence struct {
	subsequent []string
	hasRunID   bool
	runID      any
	errObj     any
}

func makeComparisonStop(slot ComparisonSlot, entry map[string]any, reason, detail string, ev *stopEvidence) map[string]any {
	if ev == nil {
		ev = &stopEvidence{}
	}
	var runID any
	if ev.hasRunID && ev.runID != nil {
		runID = ev.runID
	} else if entry != nil {
		runID = asMap(entry["run"])["run_id"]
	}
	out := map[string]any{
		"trial_id":    slot.TrialID,
		"workload_id": slot.WorkloadID,
		"block":       slot.Block,
		"side":        slot.Side,
		"bundle_key":  slot.BundleKey,
	}
	if runID != nil {
		out["run_id"] = runID
	}
	subs := ev.subsequent
	if subs == nil {
		subs = []string{}
	}
	out["reason"], out["detail"], out["subsequent_run_ids"] = reason, detail, subs
	if ev.errObj != nil {
		out["error"] = ev.errObj
	}
	return out
}

func laterSlotRunIDs(slots []ComparisonSlot, pos int, byTrial map[string][]map[string]any) []string {
	out := []string{}
	for _, s := range slots[pos+1:] {
		for _, later := range byTrial[s.TrialID] {
			out = append(out, pythonStr(asMap(later["run"])["run_id"]))
		}
	}
	return out
}

func batchRejectionStop(plan map[string]any, rejections []map[string]any) map[string]any {
	planned := map[string]bool{}
	for _, t := range asMapSlice(plan["trials"]) {
		planned[asString(t["trial_id"])] = true
	}
	for _, rej := range rejections {
		if tid, ok := rej["trial_id"].(string); ok && planned[tid] && asString(rej["reason"]) != ComparisonUnplannedTrial {
			continue
		}
		const detail = "rejection_outside_planned_slots"
		errVal := rej["error"]
		if errVal == nil {
			r := rej["detail"]
			if !isTruthy(r) {
				r = rej["reason"]
			}
			if !isTruthy(r) {
				r = detail
			}
			errVal = map[string]any{"reason": r}
		}
		out := map[string]any{
			"reason":             ComparisonHistoryIdentityError,
			"detail":             detail,
			"subsequent_run_ids": []string{},
			"error":              errVal,
		}
		if rej["trial_id"] != nil {
			out["trial_id"] = rej["trial_id"]
		}
		if rej["run_id"] != nil {
			out["run_id"] = rej["run_id"]
		}
		return out
	}
	return nil
}

type rejectionPriorityKey struct {
	rank   int
	detail string
	runID  string
	path   string
}

func rejectionPriority(rej map[string]any) rejectionPriorityKey {
	rank := 1
	if asString(rej["reason"]) == ComparisonDuplicateAttempt {
		rank = 2
	}
	det, rid, p := "", "", ""
	if isTruthy(rej["detail"]) {
		det = pythonStr(rej["detail"])
	}
	if isTruthy(rej["run_id"]) {
		rid = pythonStr(rej["run_id"])
	}
	if isTruthy(rej["path"]) {
		p = pythonStr(rej["path"])
	}
	return rejectionPriorityKey{rank: rank, detail: det, runID: rid, path: p}
}

func compareRejectionPriority(a, b rejectionPriorityKey) int {
	if a.rank != b.rank {
		return a.rank - b.rank
	}
	if a.detail != b.detail {
		if a.detail < b.detail {
			return -1
		}
		return 1
	}
	if a.runID != b.runID {
		if a.runID < b.runID {
			return -1
		}
		return 1
	}
	if a.path < b.path {
		return -1
	}
	if a.path > b.path {
		return 1
	}
	return 0
}

func terminalSlotStop(slot ComparisonSlot, entry map[string]any) map[string]any {
	summary := asMap(entry["summary"])
	stopReason := asString(summary["stop_reason"])
	reqs := asMapSlice(entry["requests"])
	hasCancelled, hasFailed, hasNonCompleted := false, false, false
	for _, r := range reqs {
		st := asString(r["execution_state"])
		if st == "cancelled" {
			hasCancelled = true
		}
		if st == "failed" || st == "invalid" || st == "not_executed" {
			hasFailed = true
		}
		if st != "completed" {
			hasNonCompleted = true
		}
	}
	if stopReason == "user_cancelled" || hasCancelled {
		return makeComparisonStop(slot, entry, ComparisonHistoryCancelled, "user_cancelled", nil)
	}
	if stopReason != "plan_finished" || hasFailed {
		det := "failed_request"
		if stopReason != "plan_finished" {
			det = stopReason
		}
		return makeComparisonStop(slot, entry, ComparisonHistoryFailed, det, nil)
	}
	if hasNonCompleted || !isTruthy(summary["scope_complete"]) || !isTruthy(summary["evidence_complete"]) {
		return makeComparisonStop(slot, entry, ComparisonHistoryIncomplete, "incomplete_success", nil)
	}
	return nil
}

// ComparisonHistoryStop returns the earliest comparison-specific stop in frozen slot order,
// matching cli/src/inferyard/analysis/engine_comparison_v2.py:comparison_history_stop.
func ComparisonHistoryStop(
	plan map[string]any,
	runs []map[string]any,
	rejections []map[string]any,
) (map[string]any, error) {
	slots, err := ComparisonSlots(plan)
	if err != nil {
		return nil, err
	}
	byTrial := map[string][]map[string]any{}
	for _, entry := range runs {
		tid := pythonStr(asMap(entry["run"])["trial_id"])
		byTrial[tid] = append(byTrial[tid], entry)
	}
	rejByTrial := map[string][]map[string]any{}
	for _, rej := range rejections {
		if rej["trial_id"] != nil {
			tid := pythonStr(rej["trial_id"])
			rejByTrial[tid] = append(rejByTrial[tid], rej)
		}
	}
	for pos, slot := range slots {
		if rejected := rejByTrial[slot.TrialID]; len(rejected) > 0 {
			chosen := rejected[0]
			bestKey := rejectionPriority(chosen)
			for _, cand := range rejected[1:] {
				if ck := rejectionPriority(cand); compareRejectionPriority(ck, bestKey) < 0 {
					chosen, bestKey = cand, ck
				}
			}
			errVal := chosen["error"]
			detail := asString(chosen["detail"])
			if detail == "" {
				if em := asMap(errVal); em != nil {
					detail = asString(em["reason"])
				} else {
					detail = asString(chosen["reason"])
				}
			}
			errOut := errVal
			if errOut == nil {
				errOut = map[string]any{"reason": detail}
			}
			return makeComparisonStop(slot, nil, ComparisonHistoryIdentityError, detail, &stopEvidence{
				subsequent: laterSlotRunIDs(slots, pos, byTrial),
				hasRunID:   chosen["run_id"] != nil,
				runID:      chosen["run_id"],
				errObj:     errOut,
			}), nil
		}
		if attempts := byTrial[slot.TrialID]; len(attempts) > 0 {
			later := laterSlotRunIDs(slots, pos, byTrial)
			if len(attempts) != 1 {
				return makeComparisonStop(slot, attempts[0], ComparisonHistoryIdentityError, "duplicate_trial_attempt", &stopEvidence{
					subsequent: later,
				}), nil
			}
			if stop := terminalSlotStop(slot, attempts[0]); stop != nil {
				stop["subsequent_run_ids"] = later
				return stop, nil
			}
			continue
		}
		if later := laterSlotRunIDs(slots, pos, byTrial); len(later) > 0 {
			return makeComparisonStop(slot, nil, ComparisonHistoryIdentityError, "subsequent_run_present", &stopEvidence{
				subsequent: later,
			}), nil
		}
	}
	return batchRejectionStop(plan, rejections), nil
}
