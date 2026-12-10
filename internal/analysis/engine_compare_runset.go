package analysis

import "fmt"

type runSetDupKey struct {
	hasRunID bool
	runID    string
	path     string
}

type runSetState struct {
	runSet         map[string]any
	seen           map[string]map[string]any
	rejected       map[string]bool
	duplicatePaths map[runSetDupKey]bool
}

func (s *runSetState) recordDuplicate(trialID, runID, pathVal any, detail string) {
	ridStr, isStr := runID.(string)
	key := runSetDupKey{hasRunID: isStr, runID: ridStr, path: pythonStr(pathVal)}
	if !s.duplicatePaths[key] {
		s.duplicatePaths[key] = true
		dups := s.runSet["duplicates"].([]map[string]any)
		s.runSet["duplicates"] = append(dups, map[string]any{
			"trial_id": trialID, "run_id": runID, "path": pythonStr(pathVal), "detail": detail,
		})
	}
}

func (s *runSetState) registerIdentity(entry map[string]any) {
	run := asMap(entry["run"])
	rid, ok := run["run_id"].(string)
	if !ok {
		return
	}
	if prev, exists := s.seen[rid]; exists {
		for _, item := range []map[string]any{prev, entry} {
			itemRun := asMap(item["run"])
			s.recordDuplicate(itemRun["trial_id"], rid, item["path"], "duplicate_run_id")
			s.rejected[pythonStr(itemRun["trial_id"])] = true
		}
		return
	}
	s.seen[rid] = entry
}

func classifyRunSetRuns(
	plan map[string]any,
	bySlot map[string]ComparisonSlot,
	runs []map[string]any,
	state *runSetState,
) map[string][]map[string]any {
	byTrial := map[string][]map[string]any{}
	exp, rs := asMap(plan["experiment"]), state.runSet
	for _, entry := range runs {
		run := asMap(entry["run"])
		tid := pythonStr(run["trial_id"])
		slot, hasSlot := bySlot[tid]
		var wid, blk, side, bkey any
		if hasSlot {
			wid, blk, side, bkey = slot.WorkloadID, slot.Block, slot.Side, slot.BundleKey
		}
		label := map[string]any{
			"trial_id": run["trial_id"], "run_id": run["run_id"], "path": pythonStr(entry["path"]),
			"workload_id": wid, "block": blk, "side": side, "bundle_key": bkey,
		}
		rs["observed_runs"] = append(rs["observed_runs"].([]map[string]any), label)
		if isTruthy(entry["identity_error"]) {
			m := shallowCopyMap(label)
			m["detail"], m["error"] = entry["identity_error"], entry["identity_error_detail"]
			rs["mismatched"] = append(rs["mismatched"].([]map[string]any), m)
			state.rejected[tid] = true
			state.registerIdentity(entry)
			continue
		}
		if !hasSlot {
			rs["unplanned"] = append(rs["unplanned"].([]map[string]any), map[string]any{
				"trial_id": run["trial_id"], "run_id": run["run_id"], "path": pythonStr(entry["path"]),
			})
			state.registerIdentity(entry)
			continue
		}
		planMismatch := !deepEqualJSON(run["plan_sha256"], plan["plan_sha256"]) ||
			!deepEqualJSON(run["experiment_id"], exp["experiment_id"]) ||
			!deepEqualJSON(run["definition_versions"], exp["definition_versions"])
		ridStr, ridIsStr := run["run_id"].(string)
		dup := ridIsStr && state.seen[ridStr] != nil
		state.registerIdentity(entry)
		if planMismatch {
			rs["mismatched"] = append(rs["mismatched"].([]map[string]any), map[string]any{
				"trial_id": run["trial_id"], "run_id": run["run_id"],
				"path": pythonStr(entry["path"]), "detail": ComparisonRunPlanMismatch,
			})
			state.rejected[tid] = true
		} else if !dup {
			byTrial[tid] = append(byTrial[tid], entry)
		}
	}
	return byTrial
}

func classifyRunSetRejections(
	bySlot map[string]ComparisonSlot,
	rejections []map[string]any,
	state *runSetState,
	diagnostics *[]map[string]any,
) {
	rs := state.runSet
	for _, rej := range rejections {
		tid, reason := rej["trial_id"], rej["reason"]
		tidStr, tidIsStr := tid.(string)
		slot, hasSlot := ComparisonSlot{}, false
		if tidIsStr {
			slot, hasSlot = bySlot[tidStr]
		}
		state.registerIdentity(map[string]any{
			"run": map[string]any{"trial_id": tid, "run_id": rej["run_id"]}, "path": rej["path"],
		})
		if asString(reason) == ComparisonUnplannedTrial {
			rs["unplanned"] = append(rs["unplanned"].([]map[string]any), map[string]any{
				"trial_id": tid, "run_id": rej["run_id"], "path": rej["path"],
				"detail": "unplanned_run_present", "error": rej["error"],
			})
			continue
		}
		if !hasSlot {
			canonical := ComparisonHistoryIdentityError
			if rStr, ok := reason.(string); ok && rejectionClassifications[rStr] {
				canonical = rStr
			}
			appendComparisonDiagnostic(diagnostics, canonical, map[string]any{
				"trial_id": tid, "run_id": rej["run_id"], "path": rej["path"],
				"detail": rej["detail"], "error": rej["error"],
			})
			continue
		}
		state.rejected[slot.TrialID] = true
		obsRow := SlotLabel(slot)
		obsRow["run_id"], obsRow["path"] = rej["run_id"], rej["path"]
		rs["observed_runs"] = append(rs["observed_runs"].([]map[string]any), obsRow)
		if asString(reason) == ComparisonDuplicateAttempt {
			det := "duplicate_trial_attempt"
			if dStr, ok := rej["detail"].(string); ok && dStr != "" {
				det = dStr
			}
			state.recordDuplicate(slot.TrialID, rej["run_id"], rej["path"], det)
		} else {
			det := rej["detail"]
			if asString(reason) == ComparisonRunPlanMismatch {
				det = ComparisonRunPlanMismatch
			} else if !isTruthy(det) {
				det = "run_unreadable"
			}
			rs["mismatched"] = append(rs["mismatched"].([]map[string]any), map[string]any{
				"trial_id": slot.TrialID, "run_id": rej["run_id"], "path": rej["path"],
				"detail": det, "error": rej["error"],
			})
		}
	}
}

func extraRunSetRejections(rs map[string]any) []map[string]any {
	rows := []map[string]any{}
	for _, r := range rs["mismatched"].([]map[string]any) {
		reason := ComparisonHistoryIdentityError
		if asString(r["detail"]) == ComparisonRunPlanMismatch {
			reason = ComparisonRunPlanMismatch
		}
		cp := shallowCopyMap(r)
		cp["reason"] = reason
		rows = append(rows, cp)
	}
	for _, r := range rs["unplanned"].([]map[string]any) {
		cp := shallowCopyMap(r)
		cp["reason"] = ComparisonUnplannedTrial
		rows = append(rows, cp)
	}
	for _, r := range rs["duplicates"].([]map[string]any) {
		if asString(r["detail"]) == "duplicate_run_id" {
			cp := shallowCopyMap(r)
			cp["reason"] = ComparisonDuplicateAttempt
			rows = append(rows, cp)
		}
	}
	return rows
}

func selectSlotAttempts(
	slots []ComparisonSlot,
	byTrial map[string][]map[string]any,
	state *runSetState,
	historyStop map[string]any,
) map[string]map[string]any {
	selected, rs := map[string]map[string]any{}, state.runSet
	for _, slot := range slots {
		if state.rejected[slot.TrialID] {
			continue
		}
		attempts := byTrial[slot.TrialID]
		if len(attempts) == 0 {
			rs["missing"] = append(rs["missing"].([]map[string]any), SlotLabel(slot))
		} else if len(attempts) != 1 {
			rids := make([]any, len(attempts))
			for i, e := range attempts {
				rids[i] = asMap(e["run"])["run_id"]
			}
			rs["duplicates"] = append(rs["duplicates"].([]map[string]any), map[string]any{
				"trial_id": slot.TrialID, "run_ids": rids, "detail": "multiple_attempts",
			})
		} else {
			selected[slot.TrialID] = attempts[0]
		}
	}
	if historyStop != nil && historyStop["trial_id"] != nil {
		stopTID := asString(historyStop["trial_id"])
		expTrials := rs["expected_trials"].([]string)
		pos := make(map[string]int, len(expTrials))
		for i, tid := range expTrials {
			pos[tid] = i
		}
		if stopIdx, ok := pos[stopTID]; ok {
			kept := []map[string]any{}
			for _, r := range rs["missing"].([]map[string]any) {
				idx, exists := pos[asString(r["trial_id"])]
				if !exists {
					idx = -1
				}
				if idx <= stopIdx {
					kept = append(kept, r)
				}
			}
			rs["missing"] = kept
		}
	}
	return selected
}

// BuildEngineComparisonRunSet classifies runs/rejections, computes handoff & service checks,
// history stop, bundle groups, and diagnostics, matching engine_comparison_runset.build_run_set.
func BuildEngineComparisonRunSet(
	plan map[string]any,
	slots []ComparisonSlot,
	runs []map[string]any,
	rejections []map[string]any,
	planHashOK bool,
) map[string]any {
	diagnostics := []map[string]any{}
	if !planHashOK {
		appendComparisonDiagnostic(&diagnostics, ComparisonPlanHashMismatch, map[string]any{"detail": "batch_plan_mismatch"})
	}
	expectedTrials := make([]string, len(slots))
	bySlot := make(map[string]ComparisonSlot, len(slots))
	for i, s := range slots {
		expectedTrials[i] = s.TrialID
		bySlot[s.TrialID] = s
	}
	rs := map[string]any{
		"expected_trials": expectedTrials, "observed_runs": []map[string]any{},
		"missing": []map[string]any{}, "unplanned": []map[string]any{},
		"mismatched": []map[string]any{}, "duplicates": []map[string]any{},
	}
	state := &runSetState{
		runSet: rs, seen: map[string]map[string]any{},
		rejected: map[string]bool{}, duplicatePaths: map[runSetDupKey]bool{},
	}
	byTrial := classifyRunSetRuns(plan, bySlot, runs, state)
	classifyRunSetRejections(bySlot, rejections, state, &diagnostics)
	allRej := append(append([]map[string]any(nil), rejections...), extraRunSetRejections(rs)...)
	historyStop, _ := ComparisonHistoryStop(plan, runs, allRej)
	selected := selectSlotAttempts(slots, byTrial, state, historyStop)

	for _, row := range rs["missing"].([]map[string]any) {
		appendComparisonDiagnostic(&diagnostics, ComparisonPlannedRunMissing, map[string]any{
			"trial_id": row["trial_id"], "workload_id": row["workload_id"],
		})
	}
	for _, row := range rs["unplanned"].([]map[string]any) {
		det := row["detail"]
		if !isTruthy(det) {
			det = "unplanned_run_present"
		}
		appendComparisonDiagnostic(&diagnostics, ComparisonUnplannedTrial, map[string]any{
			"trial_id": row["trial_id"], "run_id": row["run_id"], "detail": det, "error": row["error"],
		})
	}
	for _, row := range rs["mismatched"].([]map[string]any) {
		reason := ComparisonHistoryIdentityError
		if asString(row["detail"]) == ComparisonRunPlanMismatch {
			reason = ComparisonRunPlanMismatch
		}
		appendComparisonDiagnostic(&diagnostics, reason, map[string]any{
			"trial_id": row["trial_id"], "run_id": row["run_id"], "detail": row["detail"], "error": row["error"],
		})
	}
	for _, row := range rs["duplicates"].([]map[string]any) {
		appendComparisonDiagnostic(&diagnostics, ComparisonDuplicateAttempt, map[string]any{
			"trial_id": row["trial_id"], "run_id": row["run_id"], "detail": row["detail"],
		})
	}
	runSetServiceDiagnostics(slots, selected, &diagnostics)
	handoff := runSetHandoffRows(slots, selected, &diagnostics)
	if historyStop != nil {
		appendComparisonDiagnostic(&diagnostics, fmt.Sprint(historyStop["reason"]), map[string]any{
			"trial_id": historyStop["trial_id"], "run_id": historyStop["run_id"],
			"detail": historyStop["detail"], "error": historyStop["error"],
		})
	}
	handoffBlockers := []map[string]any{}
	for _, r := range handoff {
		st := asString(r["status"])
		if st != "ok" && st != "not_checked" && st != "not_selected" {
			handoffBlockers = append(handoffBlockers, r)
		}
	}
	return map[string]any{
		"run_set":      rs,
		"handoff":      map[string]any{"slots": handoff, "blockers": handoffBlockers},
		"history_stop": historyStop,
		"bundles":      runSetBundleGroups(plan, slots, selected),
		"diagnostics":  diagnostics,
	}
}
