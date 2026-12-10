package evidence

// ProjectionEvents is the minimal event_type subset retained in projection mode.
var ProjectionEvents = map[string]bool{
	"request_started":  true,
	"request_finished": true,
	"score":            true,
	"duration_started": true,
	"duration_closed":  true,
	"run_stopped":      true,
	"idle_observed":    true,
	"native_observed":  true,
}

// ReduceOptions provides optional trial context to ReduceEvents.
type ReduceOptions struct {
	Run        map[string]any
	Selection  map[string]any
	Cases      map[string]map[string]any
	Duration   map[string]any
	Projection bool
}

// ReducedLedger holds the reduced formal request rows, shared clock ID, and stop reason.
type ReducedLedger struct {
	Requests   []map[string]any
	ClockID    string
	StopReason string
}

// ValidateCapacityStop replays the frozen first-failure stopping invariant from request evidence.
func ValidateCapacityStop(experiment map[string]any, requests []map[string]any, stopReason string) error {
	if experiment == nil || experiment["capacity_stop"] != "first_failed_request" {
		return nil
	}
	firstFailure := -1
	for i, r := range requests {
		if r["execution_state"] == "failed" {
			firstFailure = i
			break
		}
	}
	if firstFailure >= 0 {
		if stopReason == "plan_finished" {
			return NewEvidenceError("capacity_stop_protocol_violated")
		}
		for _, r := range requests[firstFailure+1:] {
			if r["request_id"] != nil {
				return NewEvidenceError("capacity_stop_protocol_violated")
			}
		}
		return nil
	}
	if stopReason == "capacity_scan_failed_request" {
		return NewEvidenceError("capacity_stop_without_failed_request")
	}
	return nil
}

// ServiceDrain extracts reuse/idle drain proof from validated, sealed events.
func ServiceDrain(events []map[string]any, sealed, truncated bool, observation map[string]any) map[string]any {
	if !sealed || truncated || (observation != nil && observation["mode"] == "native") {
		return nil
	}
	var latest any
	var proof map[string]any
	for _, event := range events {
		kind, _ := event["event_type"].(string)
		data, _ := asMap(event["data"])
		if kind == "request_started" {
			latest, proof = event["request_id"], nil
		} else if kind == "idle_observed" {
			proof = nil
			if event["request_id"] == latest && data["state"] == "idle" {
				ok := data["source"] == "/slots:is_processing" && observation == nil
				if !ok && observation != nil && observation["mode"] == "lab" && data["source"] == "/lab/v1/lifecycle" {
					if snap, hasSnap := asMap(data["lab_snapshot"]); hasSnap {
						life, _ := asMap(snap["lifecycle"])
						req, hasReq := asMap(snap["request"])
						if isLabIdleMap(life) {
							if hasReq {
								ok = req["phase"] == "released"
							} else {
								ok = latest == nil
							}
						}
					}
				}
				if ok {
					proof = map[string]any{
						"event_seq":        event["seq"],
						"request_id":       latest,
						"source":           data["source"],
						"completion_scope": "engine_idle",
					}
				}
			}
		}
	}
	return proof
}

// ReduceTrialEvents loads inputs and events from trial and reduces the request event ledger.
func ReduceTrialEvents(trial *TrialEvidence, projection bool) (*ReducedLedger, error) {
	runDoc, err := trial.Run()
	if err != nil {
		return nil, err
	}
	planDoc, err := trial.Plan()
	if err != nil {
		return nil, err
	}
	selDoc, err := trial.Selection()
	if err != nil {
		return nil, err
	}
	bundleDoc, err := trial.Bundle()
	if err != nil {
		return nil, err
	}
	events, _, err := trial.Events()
	if err != nil {
		return nil, err
	}
	cases := bundleCasesMap(bundleDoc)
	var duration map[string]any
	if exp, ok := asMap(planDoc["experiment"]); ok {
		trialID, _ := runDoc["trial_id"].(string)
		var workloadID string
		if trials, ok := asSlice(planDoc["trials"]); ok {
			for _, rt := range trials {
				if tm, ok := asMap(rt); ok && tm["trial_id"] == trialID {
					workloadID, _ = tm["workload_id"].(string)
					break
				}
			}
		}
		if workloads, ok := asSlice(exp["workloads"]); ok {
			for _, rw := range workloads {
				if wm, ok := asMap(rw); ok && wm["workload_id"] == workloadID {
					if proto, ok := asMap(wm["protocol"]); ok && proto["kind"] == "duration" {
						duration = proto
					}
					break
				}
			}
		}
	}
	return ReduceEvents(events, ReduceOptions{
		Run: runDoc, Selection: selDoc, Cases: cases, Duration: duration, Projection: projection,
	})
}

// ReduceEvents validates and reduces an event stream into per-case formal request rows.
func ReduceEvents(events []map[string]any, opts ReduceOptions) (*ReducedLedger, error) {
	var selected []string
	if opts.Selection != nil {
		selected, _ = stringSliceField(opts.Selection, "case_ids")
	}
	starts := map[string]map[string]any{}
	terminals := map[string]map[string]any{}
	scores := map[string]map[string]any{}
	formal := map[int]string{}
	formalCaseOrder := []string{}
	protoMap := map[string]*requestProtocolState{}

	var active, clock, stopped string
	var prevTime int64
	hasClock := false

	for idx, event := range events {
		expectedSeq := int64(idx + 1)
		evType, evTypeOk := event["event_type"].(string)
		if opts.Projection && (!evTypeOk || !ProjectionEvents[evType]) {
			continue
		}
		if err := validateEventDocument(event); err != nil {
			return nil, err
		}
		sv, _ := asInt64(event["schema_version"])
		seq, _ := asInt64(event["seq"])
		if sv != SchemaVersion || seq != expectedSeq {
			return nil, NewEvidenceError("invalid_event_sequence")
		}
		if opts.Run != nil {
			for _, k := range []string{"run_id", "experiment_id", "trial_id"} {
				if event[k] != opts.Run[k] {
					return nil, NewEvidenceError("event_trial_identity_mismatch")
				}
			}
		}
		evClock, _ := event["clock_id"].(string)
		mono, _ := asNonNegInt(event["monotonic_ns"])
		if !hasClock {
			clock = evClock
			hasClock = true
		}
		if evClock != clock || mono < prevTime {
			return nil, NewEvidenceError("invalid_event_clock")
		}
		prevTime = mono
		if stopped != "" {
			return nil, NewEvidenceError("event_after_run_stopped")
		}
		key, _ := event["request_id"].(string)
		hasKey := event["request_id"] != nil
		phase, _ := event["phase"].(string)
		data, _ := asMap(event["data"])

		switch evType {
		case "request_started":
			if _, dup := starts[key]; dup || active != "" {
				return nil, NewEvidenceError("duplicate_or_overlapping_request")
			}
			if phase != "probe" && phase != "warmup" && phase != "formal" {
				return nil, NewEvidenceError("invalid_request_phase")
			}
			if phase == "formal" {
				if opts.Run != nil && opts.Run["kind"] == "check" {
					return nil, NewEvidenceError("check_cannot_execute_formal_cases")
				}
				offset := len(formal)
				planIdx, _ := asNonNegInt(data["plan_index"])
				caseID, _ := data["case_id"].(string)
				if opts.Selection != nil {
					maxReqs := len(selected)
					if opts.Duration != nil {
						if mr, ok := asPosInt(opts.Duration["max_requests"]); ok {
							maxReqs = int(mr)
						}
					}
					if len(selected) == 0 || offset >= maxReqs || int(planIdx) != offset || caseID != selected[offset%len(selected)] {
						return nil, NewEvidenceError("formal_plan_identity_mismatch")
					}
				} else if int(planIdx) != offset {
					return nil, NewEvidenceError("formal_plan_identity_mismatch")
				}
				formal[offset] = key
				formalCaseOrder = append(formalCaseOrder, caseID)
			} else if data["case_id"] != nil || data["plan_index"] != nil {
				return nil, NewEvidenceError("nonformal_case_identity")
			}
			starts[key] = event
			active = key
			protoMap[key] = &requestProtocolState{}

		case "request_finished":
			startEv, hasStart := starts[key]
			_, dupTerm := terminals[key]
			if !hasKey || key != active || !hasStart || dupTerm {
				return nil, NewEvidenceError("invalid_request_terminal")
			}
			tSend, _ := asNonNegInt(data["t_send_ns"])
			startMono, _ := asNonNegInt(startEv["monotonic_ns"])
			if phase != startEv["phase"] || tSend < startMono {
				return nil, NewEvidenceError("terminal_binding_mismatch")
			}
			if !opts.Projection {
				if err := verifyTerminalAgainstProtocol(data, protoMap[key]); err != nil {
					return nil, err
				}
			}
			terminals[key] = data
			active = ""

		case "score":
			term, hasTerm := terminals[key]
			_, dupScore := scores[key]
			if active != "" || !hasTerm || dupScore || starts[key]["phase"] != "formal" || phase != "scoring" || term["execution_state"] != "completed" {
				return nil, NewEvidenceError("invalid_score_sequence")
			}
			if opts.Cases != nil {
				startData, _ := asMap(starts[key]["data"])
				cid, _ := startData["case_id"].(string)
				if c, ok := opts.Cases[cid]; !ok || data["category"] != c["category"] {
					return nil, NewEvidenceError("score_identity_mismatch")
				}
			}
			if opts.Selection != nil && data["scorer_sha256"] != opts.Selection["scorer_sha256"] {
				return nil, NewEvidenceError("score_identity_mismatch")
			}
			scores[key] = data

		case "duration_started", "duration_closed":
			if opts.Duration == nil || hasKey || phase != "formal" {
				return nil, NewEvidenceError("unexpected_duration_event")
			}
			if active != "" && (evType == "duration_started" || data["reason"] == "duration_elapsed") {
				return nil, NewEvidenceError("duration_boundary_with_active_request")
			}

		case "run_stopped":
			if hasKey || phase != "finalizing" {
				return nil, NewEvidenceError("invalid_run_stop")
			}
			stopped, _ = data["reason"].(string)
			if stopped == "plan_finished" && active != "" {
				return nil, NewEvidenceError("success_with_inflight_request")
			}

		case "idle_observed", "native_observed":
			if hasKey {
				if _, ok := starts[key]; !ok {
					return nil, NewEvidenceError("idle_observation_unknown_request")
				}
			}

		default:
			startEv, hasStart := starts[key]
			if !hasKey || key != active || !hasStart || phase != startEv["phase"] {
				return nil, NewEvidenceError("response_outside_active_request")
			}
			if err := applyActiveResponseEvent(evType, mono, startEv, data, protoMap[key]); err != nil {
				return nil, err
			}
		}
	}

	rows := buildReducedRows(opts, selected, formal, formalCaseOrder, terminals, scores, protoMap, clock, hasClock)
	return &ReducedLedger{Requests: rows, ClockID: clock, StopReason: stopped}, nil
}
