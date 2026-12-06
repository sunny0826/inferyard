"""Validate and reduce request events, capacity-stop invariants, and service drain proof."""

from inferyard import SCHEMA_VERSION
from inferyard.contracts.lab_observation import is_idle
from inferyard.contracts.validation import validate_document
from inferyard.errors import ContractError, EvidenceError
from inferyard.evidence.formats import require_core

PROJECTION_EVENTS = frozenset(
    "request_started request_finished score duration_started duration_closed run_stopped idle_observed native_observed".split()
)


def validate_capacity_stop(experiment, requests, stopped):
    """Replay the frozen first-failure stopping invariant from request evidence."""
    if experiment.get("capacity_stop") != "first_failed_request":
        return
    failures = [i for i, r in enumerate(requests) if r["execution_state"] == "failed"]
    if failures:
        if stopped == "plan_finished" or any(r["request_id"] is not None for r in requests[failures[0] + 1 :]):
            raise EvidenceError("capacity_stop_protocol_violated")
    elif stopped == "capacity_scan_failed_request":
        raise EvidenceError("capacity_stop_without_failed_request")


def service_drain(events, *, sealed, truncated, observation):
    """Extract reuse evidence from this read's validated, sealed events only."""
    if not sealed or truncated or (observation and observation["mode"] == "native"):
        return None
    latest = proof = None
    for event in events:
        kind, data = event["event_type"], event["data"]
        if kind == "request_started":
            latest, proof = event["request_id"], None
        elif kind == "idle_observed":
            proof = None
            if event["request_id"] == latest and data["state"] == "idle":
                ok = data["source"] == "/slots:is_processing" and observation is None
                if not ok and observation and observation["mode"] == "lab" and data["source"] == "/lab/v1/lifecycle" and "lab_snapshot" in data:
                    snap, req = data["lab_snapshot"], data["lab_snapshot"]["request"]
                    ok = is_idle(snap["lifecycle"]) and (req["phase"] == "released" if req else latest is None)
                if ok:
                    proof = {"event_seq": event["seq"], "request_id": latest, "source": data["source"], "completion_scope": "engine_idle"}
    return proof


def reduce_events(events, run, selection, cases, *, duration=None, _projection=False):
    """Only a durable start creates an attempt; no terminal implies tool-invalid."""
    selected = selection["case_ids"]
    starts, terminals, scores, formal, partial, protocol = {}, {}, {}, {}, {}, {}
    active = clock = stopped = None
    prev_time = 0
    for index, event in enumerate(events, 1):
        if _projection and (type(event.get("event_type")) is not str or event["event_type"] not in PROJECTION_EVENTS):
            continue
        try:
            require_core(event, "event")
            validate_document("event", event)
        except ContractError as exc:
            raise EvidenceError("invalid_event") from exc
        if event["schema_version"] != SCHEMA_VERSION or event["seq"] != index:
            raise EvidenceError("invalid_event_sequence")
        if any(event[k] != run[k] for k in ("run_id", "experiment_id", "trial_id")):
            raise EvidenceError("event_trial_identity_mismatch")
        clock = event["clock_id"] if clock is None else clock
        if event["clock_id"] != clock or event["monotonic_ns"] < prev_time:
            raise EvidenceError("invalid_event_clock")
        prev_time = event["monotonic_ns"]
        if stopped is not None:
            raise EvidenceError("event_after_run_stopped")
        key, kind, data = event["request_id"], event["event_type"], event["data"]
        if kind == "request_started":
            if key in starts or active is not None:
                raise EvidenceError("duplicate_or_overlapping_request")
            if event["phase"] not in ("probe", "warmup", "formal"):
                raise EvidenceError("invalid_request_phase")
            if event["phase"] == "formal":
                if run["kind"] == "check":
                    raise EvidenceError("check_cannot_execute_formal_cases")
                offset = len(formal)
                if offset >= (duration["max_requests"] if duration else len(selected)) or data["plan_index"] != offset or data["case_id"] != selected[offset % len(selected)]:
                    raise EvidenceError("formal_plan_identity_mismatch")
                formal[offset] = key
            elif data["case_id"] is not None or data["plan_index"] is not None:
                raise EvidenceError("nonformal_case_identity")
            starts[key], active = event, key
            partial[key] = {"content": [], "reasoning": []}
            protocol[key] = {
                "finish": None, "ended": False, "timestamps": [], "capture": None, "arrivals": [],
                "engine_timings": [], "finish_at": None, "usage": None, "lab_usage": None, "http_response": None,
            }
        elif kind == "request_finished":
            if key != active or key not in starts or key in terminals:
                raise EvidenceError("invalid_request_terminal")
            if event["phase"] != starts[key]["phase"] or data["t_send_ns"] < starts[key]["monotonic_ns"]:
                raise EvidenceError("terminal_binding_mismatch")
            if not _projection:
                proto = protocol[key]
                if any(data[c] != "".join(partial[key][c]) for c in ("content", "reasoning")):
                    raise EvidenceError("terminal_text_differs_from_events")
                if data["protocol_complete"] != proto["ended"] or data["raw_finish_reason"] != proto["finish"] or any(not data["t_send_ns"] <= t <= data["t_terminal_ns"] for t in proto["timestamps"]):
                    raise EvidenceError("terminal_protocol_differs_from_events")
                resp = proto["http_response"]
                if resp is not None and (
                    (resp["status_code"] != 200 and (data["execution_state"] != "failed" or data["error_category"] != "http_error"))
                    or (resp["status_code"] == 200 and data["error_category"] == "http_error")
                ):
                    raise EvidenceError("http_response_terminal_mismatch")
                if proto["capture"] is not None:
                    arrivals = proto["arrivals"]
                    first = arrivals[0]["monotonic_ns"] if arrivals else None
                    answer = next((a["monotonic_ns"] for a in arrivals if a["channel"] == "content"), None)
                    if first != data["t_first_content_ns"] or answer != data["t_first_answer_ns"]:
                        raise EvidenceError("arrival_first_timestamp_mismatch")
                if any(r["final"] and (proto["finish_at"] is None or r["monotonic_ns"] < proto["finish_at"]) for r in proto["engine_timings"]):
                    raise EvidenceError("engine_timings_final_before_finish")
                usage = proto["usage"] or {}
                cnt = usage.get("completion_tokens")
                expected_usage = (cnt, usage.get("source") if cnt is not None else None, usage.get("scope") if cnt is not None else None)
                if tuple(data[k] for k in ("completion_tokens", "token_source", "token_scope")) != expected_usage:
                    raise EvidenceError("terminal_usage_differs_from_events")
            terminals[key], active = data, None
        elif kind == "score":
            if active is not None or key not in terminals or key in scores or starts[key]["phase"] != "formal" or event["phase"] != "scoring" or terminals[key]["execution_state"] != "completed":
                raise EvidenceError("invalid_score_sequence")
            if data["category"] != cases[starts[key]["data"]["case_id"]]["category"] or data["scorer_sha256"] != selection["scorer_sha256"]:
                raise EvidenceError("score_identity_mismatch")
            scores[key] = data
        elif kind in ("duration_started", "duration_closed"):
            if duration is None or key is not None or event["phase"] != "formal":
                raise EvidenceError("unexpected_duration_event")
            if active is not None and (kind == "duration_started" or data.get("reason") == "duration_elapsed"):
                raise EvidenceError("duration_boundary_with_active_request")
        elif kind == "run_stopped":
            if key is not None or event["phase"] != "finalizing":
                raise EvidenceError("invalid_run_stop")
            stopped = data["reason"]
            if stopped == "plan_finished" and active is not None:
                raise EvidenceError("success_with_inflight_request")
        elif kind in ("idle_observed", "native_observed"):
            if key is not None and key not in starts:
                raise EvidenceError("idle_observation_unknown_request")
        else:
            if key != active or key not in starts or event["phase"] != starts[key]["phase"]:
                raise EvidenceError("response_outside_active_request")
            proto = protocol[key]
            if proto["ended"]:
                raise EvidenceError("response_after_protocol_end")
            proto["timestamps"].append(event["monotonic_ns"])
            if kind == "arrival_capture":
                if proto["capture"] is not None or len(proto["timestamps"]) != 1:
                    raise EvidenceError("invalid_arrival_capture_sequence")
                if data["streaming"] != starts[key]["data"]["body"]["stream"]:
                    raise EvidenceError("arrival_stream_mode_mismatch")
                proto["capture"] = data
            elif kind == "http_response":
                if proto["capture"] is None or proto["http_response"] is not None or len(proto["timestamps"]) != 2:
                    raise EvidenceError("invalid_http_response_sequence")
                proto["http_response"] = data
            elif proto["http_response"] is not None and proto["http_response"]["status_code"] != 200:
                raise EvidenceError("response_payload_after_http_error")
            elif kind == "block_arrived":
                if proto["capture"] is None or proto["finish"] is not None or data["index"] != len(proto["arrivals"]) + 1:
                    raise EvidenceError("invalid_arrival_sequence")
                proto["arrivals"].append({**data, "monotonic_ns": event["monotonic_ns"]})
            elif kind == "engine_timings":
                if proto["capture"] is None:
                    raise EvidenceError("engine_timings_without_capture")
                proto["engine_timings"].append({**data, "monotonic_ns": event["monotonic_ns"]})
            elif kind in ("usage", "lab_usage"):
                proto[kind] = data
            elif kind in ("content", "reasoning"):
                partial[key][kind].append(data["text"])
            elif kind == "finish":
                if proto["finish"] is not None:
                    raise EvidenceError("duplicate_finish")
                proto["finish"], proto["finish_at"] = data["raw_finish_reason"], event["monotonic_ns"]
            elif kind == "protocol_end":
                if proto["finish"] not in ("stop", "length"):
                    raise EvidenceError("protocol_end_without_finish")
                proto["ended"] = True

    rows = []
    sequence = [selected[i % len(selected)] for i in range(len(formal))] if duration else selected
    for offset, cid in enumerate(sequence):
        case, key = cases[cid], formal.get(offset)
        row = {
            "case_id": cid, "category": case["category"], "plan_index": offset, "request_id": key,
            "clock_id": clock, "execution_state": "not_executed", "quality_state": "not_scored",
            "error_category": "not_started", "content": "", "reasoning": "", "score": None,
        }
        if key is not None:
            if not _projection:
                p = protocol[key]
                row.update(http_response=p["http_response"], arrival_capture=p["capture"], block_arrivals=p["arrivals"], engine_timings=p["engine_timings"], usage_detail=p["lab_usage"])
            if key not in terminals:
                row.update(execution_state="invalid", error_category="tool_interrupted", content="".join(partial[key]["content"]), reasoning="".join(partial[key]["reasoning"]))
            else:
                row.update(terminals[key], score=scores.get(key))
                row["quality_state"] = (
                    "not_applicable" if case["category"] in ("performance", "svg")
                    else scores[key]["quality_state"] if key in scores
                    else "fail" if row["execution_state"] == "failed"
                    else "unscorable" if row["execution_state"] == "completed"
                    else "not_scored"
                )
        rows.append(row)
    return rows, clock, stopped
