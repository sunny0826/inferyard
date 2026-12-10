package evidence

import "sort"

func conditionalTimes(events []map[string]any, clockID string) ([]int64, error) {
	out := make([]int64, 0, len(events))
	for _, ev := range events {
		val, ok := asNonNegInt(ev["monotonic_ns"])
		if ev["clock_id"] != clockID || !ok {
			return nil, NewEvidenceError("imported_event_clock_unknown_or_mixed")
		}
		if len(out) > 0 && val < out[len(out)-1] {
			return nil, NewEvidenceError("imported_event_clock_reversed")
		}
		out = append(out, val)
	}
	return out, nil
}

func floatMedian(vals []float64) float64 {
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2
}

func extractEventList(row map[string]any) ([]map[string]any, error) {
	raw, exists := row["events"]
	if !exists || raw == nil {
		return []map[string]any{}, nil
	}
	sl, ok := asSlice(raw)
	if !ok || len(sl) > 100000 {
		return nil, NewEvidenceError("conditional_event_import_row_invalid")
	}
	out := make([]map[string]any, len(sl))
	for i, item := range sl {
		m, mOk := asMap(item)
		if !mOk {
			return nil, NewEvidenceError("conditional_event_import_row_invalid")
		}
		out[i] = m
	}
	return out, nil
}

func reduceTokenIntervals(row map[string]any, clockID string) (map[string]any, error) {
	if row["source_semantics"] != "verified_per_token_events" {
		return map[string]any{"value": nil, "reason": "true_token_events_unavailable", "unit": "ms"}, nil
	}
	events, err := extractEventList(row)
	if err != nil {
		return nil, err
	}
	usage, uOk := asNonNegInt(row["usage_tokens"])
	if !uOk || int64(len(events)) != usage {
		return nil, NewEvidenceError("imported_token_event_usage_mismatch")
	}
	for i, ev := range events {
		idx, iOk := asInt64(ev["token_index"])
		tid, tOk := asNonNegInt(ev["token_id"])
		if !iOk || idx != int64(i) || !tOk || tid < 0 {
			return nil, NewEvidenceError("imported_token_event_identity_invalid")
		}
	}
	stamps, err := conditionalTimes(events, clockID)
	if err != nil {
		return nil, err
	}
	gaps := make([]float64, 0, max(0, len(stamps)-1))
	for i := 1; i < len(stamps); i++ {
		gaps = append(gaps, float64(stamps[i]-stamps[i-1])/1e6)
	}
	var val, reason any
	if len(gaps) > 0 {
		val = floatMedian(gaps)
	} else {
		reason = "fewer_than_two_token_events"
	}
	return map[string]any{
		"value": val, "reason": reason, "intervals_ms": gaps,
		"statistic": "median_true_token_interval", "unit": "ms",
	}, nil
}

func reduceQueueDelay(row map[string]any, clockID string) (map[string]any, error) {
	if row["source_semantics"] != "verified_server_queue_events" {
		return map[string]any{"value": nil, "reason": "server_queue_events_unavailable", "unit": "ms"}, nil
	}
	events, err := extractEventList(row)
	if err != nil {
		return nil, err
	}
	if len(events) != 2 || events[0]["event"] != "enqueued" || events[1]["event"] != "execution_started" ||
		!isLabel(events[0]["request_id"]) || events[0]["request_id"] != events[1]["request_id"] {
		return nil, NewEvidenceError("imported_queue_event_identity_invalid")
	}
	stamps, err := conditionalTimes(events, clockID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"value": float64(stamps[1]-stamps[0]) / 1e6, "reason": nil, "unit": "ms"}, nil
}

func reduceStartup(row map[string]any, clockID string) (map[string]any, error) {
	if row["source_semantics"] != "verified_process_lifecycle_events" {
		return map[string]any{
			"ready_seconds": nil, "first_valid_answer_seconds": nil, "reason": "startup_events_unavailable",
		}, nil
	}
	events, err := extractEventList(row)
	if err != nil {
		return nil, err
	}
	if len(events) != 3 || events[0]["event"] != "process_started" ||
		events[1]["event"] != "ready" || events[2]["event"] != "first_valid_answer" {
		return nil, NewEvidenceError("imported_lifecycle_events_incomplete")
	}
	sk, _ := row["start_kind"].(string)
	cs, _ := row["os_cache_state"].(string)
	if (sk != "cold_process" && sk != "warm_process") || (cs != "cold" && cs != "warm" && cs != "unknown") {
		return nil, NewEvidenceError("imported_lifecycle_start_policy_unknown")
	}
	var pid0, ticks0 int64
	for i, ev := range events {
		pid, pOk := asPosInt(ev["pid"])
		ticks, tOk := asPosInt(ev["process_start_ticks"])
		if !pOk || !tOk {
			return nil, NewEvidenceError("imported_lifecycle_process_changed")
		}
		if i == 0 {
			pid0, ticks0 = pid, ticks
		} else if pid != pid0 || ticks != ticks0 {
			return nil, NewEvidenceError("imported_lifecycle_process_changed")
		}
	}
	if events[2]["protocol_complete"] != true {
		return nil, NewEvidenceError("startup_first_valid_answer_unverified")
	}
	stamps, err := conditionalTimes(events, clockID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ready_seconds":              float64(stamps[1]-stamps[0]) / 1e9,
		"first_valid_answer_seconds": float64(stamps[2]-stamps[0]) / 1e9,
		"reason":                     nil,
		"start_kind":                 sk,
		"os_cache_state":             cs,
	}, nil
}

// ReduceConditionalEventImport validates and reduces explicit conditional event imports.
func ReduceConditionalEventImport(spec map[string]any, rows []map[string]any, evidenceKind string) (map[string]any, error) {
	if evidenceKind == "" {
		evidenceKind = "fixture"
	}
	clockID, cOk := spec["clock_id"].(string)
	if spec == nil || !hasExactKeys(spec, []string{"definition", "clock_id"}) ||
		spec["definition"] != "conditional_events.v1" || !cOk || clockID == "" {
		return nil, NewEvidenceError("conditional_event_import_spec_invalid")
	}
	if evidenceKind != "fixture" || len(rows) > 128 {
		return nil, NewEvidenceError("conditional_event_import_is_not_hardware_qualification")
	}
	observations := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			return nil, NewEvidenceError("conditional_event_import_row_invalid")
		}
		if rawEvs, ok := row["events"]; ok && rawEvs != nil {
			if sl, sOk := asSlice(rawEvs); !sOk || len(sl) > 100000 {
				return nil, NewEvidenceError("conditional_event_import_row_invalid")
			}
		}
		kind, _ := row["kind"].(string)
		var reduced map[string]any
		var err error
		switch kind {
		case "tokens":
			reduced, err = reduceTokenIntervals(row, clockID)
		case "queue":
			reduced, err = reduceQueueDelay(row, clockID)
		case "startup":
			reduced, err = reduceStartup(row, clockID)
		default:
			return nil, NewEvidenceError("conditional_event_import_row_invalid")
		}
		if err != nil {
			return nil, err
		}
		reduced["kind"] = kind
		observations = append(observations, reduced)
	}
	return map[string]any{
		"definition":         spec["definition"],
		"evidence_kind":      evidenceKind,
		"observations":       observations,
		"hardware_qualified": false,
		"limitations": []string{
			"import_replay_does_not_authenticate_capture_origin",
			"no_chunk_to_token_conversion",
			"startup_is_not_check_duration",
		},
	}, nil
}
