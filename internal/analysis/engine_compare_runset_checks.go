package analysis

// Engine-comparison.v2 run-set diagnostic reason constants matching engine_comparison_runset.py.
const (
	ComparisonPlanHashMismatch       = "comparison_plan_hash_mismatch"
	ComparisonPlannedRunMissing      = "planned_run_missing"
	ComparisonHandoffMissing         = "comparison_handoff_missing"
	ComparisonHandoffBroken          = "comparison_handoff_broken"
	ComparisonHandoffSlotMismatch    = "comparison_handoff_slot_mismatch"
	ComparisonServiceIdentityMissing = "comparison_service_identity_missing"
	ComparisonServiceIdentityInvalid = "comparison_service_identity_invalid"
	ComparisonServiceNotReplaced     = "comparison_service_not_replaced"
)

func appendComparisonDiagnostic(diagnostics *[]map[string]any, reason string, fields map[string]any) {
	row := map[string]any{"reason": reason}
	for k, v := range fields {
		if v != nil {
			row[k] = v
		}
	}
	for _, existing := range *diagnostics {
		if deepEqualJSON(existing, row) {
			return
		}
	}
	*diagnostics = append(*diagnostics, row)
}

type serviceIdentityKey struct {
	pid        int64
	startTicks int64
}

func runSetServiceIdentity(entry map[string]any) (serviceIdentityKey, bool) {
	svc := asMap(pathGet(entry, "identity.local_engine.binding.service"))
	if svc == nil {
		return serviceIdentityKey{}, false
	}
	pid, okP := strictInt(svc["pid"])
	ticks, okT := strictInt(svc["start_ticks"])
	if !okP || !okT {
		return serviceIdentityKey{}, false
	}
	return serviceIdentityKey{pid: pid, startTicks: ticks}, true
}

func runSetServiceDiagnostics(
	slots []ComparisonSlot,
	selected map[string]map[string]any,
	diagnostics *[]map[string]any,
) {
	seen := map[serviceIdentityKey]string{}
	for _, slot := range slots {
		entry := selected[slot.TrialID]
		if entry == nil {
			continue
		}
		svc, ok := runSetServiceIdentity(entry)
		if !ok {
			reason := ComparisonServiceIdentityInvalid
			if entry["identity"] == nil {
				reason = ComparisonServiceIdentityMissing
			}
			appendComparisonDiagnostic(diagnostics, reason, map[string]any{
				"trial_id":    slot.TrialID,
				"run_id":      asMap(entry["run"])["run_id"],
				"workload_id": slot.WorkloadID,
			})
			continue
		}
		if prevTrial, exists := seen[svc]; exists {
			appendComparisonDiagnostic(diagnostics, ComparisonServiceNotReplaced, map[string]any{
				"trial_id": slot.TrialID,
				"run_id":   asMap(entry["run"])["run_id"],
				"detail":   "same_process_as:" + prevTrial,
			})
		} else {
			seen[svc] = slot.TrialID
		}
	}
}

func runSetHandoffRows(
	slots []ComparisonSlot,
	selected map[string]map[string]any,
	diagnostics *[]map[string]any,
) []map[string]any {
	rows := make([]map[string]any, 0, len(slots))
	for pos, slot := range slots {
		entry := selected[slot.TrialID]
		var status string
		var reason, previous any
		if entry == nil {
			status = "not_selected"
		} else if binding := asMap(entry["service_binding"]); binding == nil {
			status, reason = ComparisonHandoffMissing, "sealed_service_binding_absent"
		} else if prevVal, hasPrev := binding["previous_run_id"]; !hasPrev {
			status, reason = ComparisonHandoffMissing, "previous_run_id_absent"
		} else {
			previous = prevVal
			if pos == 0 {
				if previous != nil {
					status, reason = ComparisonHandoffSlotMismatch, "first_slot_has_predecessor"
				} else {
					status = "ok"
				}
			} else if pred := selected[slots[pos-1].TrialID]; pred == nil {
				status = "not_checked"
			} else if previous == nil {
				status, reason = ComparisonHandoffMissing, "expected_predecessor_absent"
			} else if !deepEqualJSON(previous, asMap(pred["run"])["run_id"]) {
				status, reason = ComparisonHandoffBroken, "predecessor_is_not_previous_slot"
			} else {
				status = "ok"
			}
		}
		var runID any
		if entry != nil {
			runID = asMap(entry["run"])["run_id"]
		}
		if reason != nil {
			appendComparisonDiagnostic(diagnostics, status, map[string]any{
				"trial_id": slot.TrialID, "run_id": runID, "detail": reason,
			})
		}
		row := SlotLabel(slot)
		row["run_id"], row["previous_run_id"], row["status"] = runID, previous, status
		rows = append(rows, row)
	}
	return rows
}

func runSetBundleGroups(
	plan map[string]any,
	slots []ComparisonSlot,
	selected map[string]map[string]any,
) map[string]any {
	workloads := map[string]map[string]any{}
	for _, item := range asMapSlice(asMap(plan["experiment"])["workloads"]) {
		workloads[asString(item["workload_id"])] = item
	}
	groups, bundleOrder, blockCount := map[string]any{}, []string{}, 0
	for _, slot := range slots {
		if slot.Block > blockCount {
			blockCount = slot.Block
		}
		if _, exists := groups[slot.BundleKey]; !exists {
			bundleOrder = append(bundleOrder, slot.BundleKey)
			groups[slot.BundleKey] = map[string]any{
				"bundle_sha256": asMap(workloads[slot.WorkloadID]["bundle"])["sha256"],
				"left":          []any{}, "right": []any{}, "blocks": []map[string]any{},
			}
		}
	}
	type kb struct {
		key   string
		block int
	}
	byKeyBlock := map[kb]string{}
	for block := 1; block <= blockCount; block++ {
		for _, slot := range slots {
			if slot.Block != block {
				continue
			}
			entry := selected[slot.TrialID]
			if entry == nil {
				continue
			}
			rid := asMap(entry["run"])["run_id"]
			grp := asMap(groups[slot.BundleKey])
			sideKey := "right"
			if slot.Side == "a" {
				sideKey = "left"
			}
			grp[sideKey] = append(grp[sideKey].([]any), rid)
			if _, exists := byKeyBlock[kb{slot.BundleKey, block}]; !exists {
				byKeyBlock[kb{slot.BundleKey, block}] = pythonStr(rid)
			}
		}
	}
	for _, key := range bundleOrder {
		grp := asMap(groups[key])
		blks := make([]map[string]any, 0, blockCount/2)
		for pair := 1; pair <= blockCount/2; pair++ {
			lb, rb := pair*2-1, pair*2
			var lRun, rRun any
			if v, ok := byKeyBlock[kb{key, lb}]; ok {
				lRun = v
			}
			if v, ok := byKeyBlock[kb{key, rb}]; ok {
				rRun = v
			}
			blks = append(blks, map[string]any{
				"pair": pair, "left_block": lb, "right_block": rb,
				"left_run_id": lRun, "right_run_id": rRun,
			})
		}
		grp["blocks"] = blks
	}
	return groups
}
