package reporting

import (
	"slices"

	"inferyard/internal/evidence"
)

var (
	closedStates          = []string{"completed", "failed", "cancelled", "invalid", "not_executed"}
	closedCapacityIntKeys = []string{
		"begin_ns", "end_ns", "client_pid", "process_start_ticks",
		"process_cpu_ns", "event_loop_samples", "max_event_loop_lag_ns",
	}
	closedSpecKeys = map[string]bool{
		"schema_version": true, "definition": true, "case_ids": true,
		"concurrency": true, "server_slots": true, "timeout_seconds": true,
		"drain_timeout_seconds": true, "max_wall_seconds": true, "latency_limit_ms": true,
		"require_quality": true, "max_dispatch_delay_ns": true, "max_client_cpu_fraction": true,
	}
)

type closedSlotEvent struct {
	ts     int64
	change int
	slot   int64
}

func validateClosedSpec(spec map[string]any) ([]string, int64, error) {
	if spec == nil {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency", Reason: "invalid type or non-finite number"}
	}
	for k := range closedSpecKeys {
		if _, ok := spec[k]; !ok {
			return nil, 0, &evidence.ContractError{Field: "closed_concurrency." + k, Reason: "required field missing"}
		}
	}
	for k := range spec {
		if !closedSpecKeys[k] {
			return nil, 0, &evidence.ContractError{Field: "closed_concurrency." + k, Reason: "unknown field"}
		}
	}
	if sv, ok := strictInt(spec["schema_version"]); !ok || sv != evidence.SchemaVersion {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency.schema_version", Reason: "must equal the fixed contract value"}
	}
	if spec["definition"] != "closed_concurrency.v1" {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency.definition", Reason: "unsupported enum value"}
	}
	caseIDs, okCases := toStringSlice(spec["case_ids"])
	if !okCases || len(caseIDs) == 0 {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency.case_ids", Reason: "too few items"}
	}
	for _, cid := range caseIDs {
		if !isExtIdentifier(cid) {
			return nil, 0, &evidence.ContractError{Field: "closed_concurrency.case_ids", Reason: "invalid format"}
		}
	}
	conc, okConc := strictInt(spec["concurrency"])
	slots, okSlots := strictInt(spec["server_slots"])
	if !okConc || (conc != 1 && conc != 2 && conc != 4) {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency.concurrency", Reason: "unsupported enum value"}
	}
	if !okSlots || (slots != 1 && slots != 2 && slots != 4) {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency.server_slots", Reason: "unsupported enum value"}
	}
	for _, f := range []string{"timeout_seconds", "drain_timeout_seconds", "max_wall_seconds", "latency_limit_ms"} {
		v, ok := strictFiniteFloat(spec[f])
		if !ok || v <= 0 {
			return nil, 0, &evidence.ContractError{Field: "closed_concurrency." + f, Reason: "violates exclusiveMinimum"}
		}
	}
	if _, ok := spec["require_quality"].(bool); !ok {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency.require_quality", Reason: "invalid type or non-finite number"}
	}
	if _, ok := strictPosInt(spec["max_dispatch_delay_ns"]); !ok {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency.max_dispatch_delay_ns", Reason: "violates minimum"}
	}
	cpuFrac, okCPU := strictFiniteFloat(spec["max_client_cpu_fraction"])
	if !okCPU || cpuFrac <= 0 || cpuFrac > 1 {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency.max_client_cpu_fraction", Reason: "violates bounds"}
	}
	seen := make(map[string]bool, len(caseIDs))
	for _, cid := range caseIDs {
		if seen[cid] {
			return nil, 0, &evidence.ContractError{Field: "closed_concurrency.case_ids", Reason: "duplicate case"}
		}
		seen[cid] = true
	}
	if conc > slots {
		return nil, 0, &evidence.ContractError{Field: "closed_concurrency.concurrency", Reason: "exceeds frozen server slots"}
	}
	return caseIDs, conc, nil
}

func clientCapacityQualified(proof map[string]any, hasWin bool, winStart, winEnd int64, spec map[string]any) bool {
	if proof == nil || !hasWin {
		return false
	}
	if !isExtLabel(proof["clock_id"]) {
		return false
	}
	vals := make(map[string]int64, len(closedCapacityIntKeys))
	for _, k := range closedCapacityIntKeys {
		n, ok := strictNonNegInt(proof[k])
		if !ok {
			return false
		}
		vals[k] = n
	}
	span := vals["end_ns"] - vals["begin_ns"]
	maxCPU, _ := strictFiniteFloat(spec["max_client_cpu_fraction"])
	maxLag, _ := strictPosInt(spec["max_dispatch_delay_ns"])
	return span > 0 &&
		vals["begin_ns"] <= winStart && winStart <= winEnd && winEnd <= vals["end_ns"] &&
		vals["client_pid"] > 0 && vals["process_start_ticks"] > 0 &&
		vals["event_loop_samples"] >= 2 &&
		float64(vals["process_cpu_ns"])/float64(span) <= maxCPU &&
		vals["max_event_loop_lag_ns"] <= maxLag
}

// ReduceClosedConcurrency validates and reduces a closed_concurrency.v1 packet,
// matching cli/src/inferyard/extensions/closed_concurrency.py:reduce_closed.
func ReduceClosedConcurrency(
	spec map[string]any,
	rows []map[string]any,
	evidenceKind string,
	clientCapacity map[string]any,
) (map[string]any, error) {
	caseIDs, conc, err := validateClosedSpec(spec)
	if err != nil {
		return nil, err
	}
	if evidenceKind != "fixture" && evidenceKind != "live" {
		return nil, evidence.NewEvidenceError("invalid_extension_evidence_kind")
	}
	if len(rows) != len(caseIDs) {
		return nil, evidence.NewEvidenceError("closed_case_order_or_denominator_mismatch")
	}
	for i, r := range rows {
		if r == nil || !evidence.ValuesEqual(r["case_id"], caseIDs[i]) {
			return nil, evidence.NewEvidenceError("closed_case_order_or_denominator_mismatch")
		}
	}

	reqQuality := asBool(spec["require_quality"])
	latLimInt, latLimIsInt := strictInt(spec["latency_limit_ms"])
	latLimFloat, _ := strictFiniteFloat(spec["latency_limit_ms"])
	maxDispatch, _ := strictPosInt(spec["max_dispatch_delay_ns"])

	events := make([]closedSlotEvent, 0, len(rows)*2)
	ids := map[string]bool{}
	counts := map[string]int64{}
	var delays []int64
	var minWin, maxWin int64
	hasWin := false
	var good int64
	idleAll := true

	for _, row := range rows {
		state, okState := row["state"].(string)
		if !okState || !slices.Contains(closedStates, state) {
			return nil, evidence.NewEvidenceError("closed_terminal_invalid")
		}
		counts[state]++
		if state == "not_executed" {
			for _, k := range []string{"request_id", "slot_id", "send_ns", "end_ns"} {
				if row[k] != nil {
					return nil, evidence.NewEvidenceError("closed_unexecuted_has_request")
				}
			}
			continue
		}
		req, okReq := row["request_id"].(string)
		if !okReq || req == "" || ids[req] {
			return nil, evidence.NewEvidenceError("closed_request_identity_ambiguous")
		}
		ids[req] = true
		start, okS := strictInt(row["send_ns"])
		end, okE := strictInt(row["end_ns"])
		slot, okSlot := strictNonNegInt(row["slot_id"])
		if !okS || !okE || start < 0 || start >= end || !okSlot || slot > conc-1 {
			return nil, evidence.NewEvidenceError("closed_window_or_slot_invalid")
		}
		delay, okD := strictNonNegInt(row["dispatch_delay_ns"])
		if !okD {
			return nil, evidence.NewEvidenceError("closed_dispatch_evidence_missing")
		}
		delays = append(delays, delay)
		idleConf, okIdle := row["idle_confirmed"].(bool)
		qpRaw := row["quality_pass"]
		qpBool, qpIsBool := qpRaw.(bool)
		if !okIdle || (qpRaw != nil && !qpIsBool) {
			return nil, evidence.NewEvidenceError("closed_idle_or_quality_evidence_invalid")
		}
		if !idleConf {
			idleAll = false
		}
		if state == "completed" && row["protocol_complete"] != true {
			return nil, evidence.NewEvidenceError("closed_completed_protocol_missing")
		}
		drainedAt, okDr := strictInt(row["drain_end_ns"])
		if !okDr || drainedAt < end {
			return nil, evidence.NewEvidenceError("closed_drain_window_missing")
		}
		events = append(events, closedSlotEvent{ts: start, change: 1, slot: slot})
		events = append(events, closedSlotEvent{ts: drainedAt, change: -1, slot: slot})
		if !hasWin {
			minWin, maxWin, hasWin = start, drainedAt, true
		} else {
			if start < minWin {
				minWin = start
			}
			if drainedAt > maxWin {
				maxWin = drainedAt
			}
		}
		withinLat := float64(end-start) <= latLimFloat*1_000_000
		if latLimIsInt {
			withinLat = end-start <= latLimInt*1_000_000
		}
		if state == "completed" && withinLat && (!reqQuality || qpBool) {
			good++
		}
	}

	slices.SortFunc(events, func(a, b closedSlotEvent) int {
		if a.ts != b.ts {
			if a.ts < b.ts {
				return -1
			}
			return 1
		}
		if a.change != b.change {
			return a.change - b.change
		}
		if a.slot < b.slot {
			return -1
		}
		if a.slot > b.slot {
			return 1
		}
		return 0
	})
	active := map[int64]bool{}
	peak := 0
	for _, ev := range events {
		if ev.change == 1 {
			if active[ev.slot] {
				return nil, evidence.NewEvidenceError("closed_slot_overlap")
			}
			active[ev.slot] = true
			if len(active) > peak {
				peak = len(active)
			}
		} else {
			if !active[ev.slot] {
				return nil, evidence.NewEvidenceError("closed_terminal_without_active_slot")
			}
			delete(active, ev.slot)
		}
	}

	var windowOut, durationOut, n01Out, n02Out any
	if hasWin {
		windowOut = []any{minWin, maxWin}
		dur := float64(maxWin-minWin) / 1e9
		durationOut = dur
		if dur != 0 {
			n01Out = float64(counts["completed"]) / dur
			n02Out = float64(good) / dur
		}
	}
	clientOK := false
	if len(delays) > 0 {
		maxD := delays[0]
		for _, d := range delays[1:] {
			if d > maxD {
				maxD = d
			}
		}
		clientOK = maxD <= maxDispatch
	}
	complete := counts["not_executed"] == 0 && counts["invalid"] == 0 && idleAll
	capacityOK := clientCapacityQualified(clientCapacity, hasWin, minWin, maxWin, spec)
	countsOut := make(map[string]any, len(closedStates))
	for _, s := range closedStates {
		countsOut[s] = counts[s]
	}
	return map[string]any{
		"definition":                        spec["definition"],
		"evidence_kind":                     evidenceKind,
		"planned":                           len(rows),
		"counts":                            countsOut,
		"observed_peak_inflight":            peak,
		"window_seconds":                    durationOut,
		"N01_completed_requests_per_second": n01Out,
		"N02_goodput_per_second":            n02Out,
		"goodput_numerator":                 good,
		"client_dispatch_qualified":         clientOK,
		"client_capacity_qualified":         capacityOK,
		"drained":                           idleAll,
		"complete":                          complete,
		"hardware_qualified":                evidenceKind == "live" && complete && clientOK && capacityOK,
		"N03_token_ITL":                     nil,
		"N03_missing_reason":                "no_verified_per_token_events",
		"resource_window":                   windowOut,
		"limitations": []string{
			"closed_finite_request_cohort",
			"shared_process_resources_not_attributed_to_overlapping_requests",
			"not_open_arrival_load",
		},
	}, nil
}
