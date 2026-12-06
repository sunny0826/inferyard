"""Offline lab response, request-ID, parameter, and lifecycle reconstruction."""

from inferyard.adapters.lab_generation import GenerationDecoder
from inferyard.adapters.lab_parameters import (
    effective_evidence,
    response,
    validate_budget,
    validate_parameters,
    values_equal,
)
from inferyard.adapters.requests import request_body
from inferyard.contracts.engine_profiles import is_local
from inferyard.contracts.lab_observation import LabProtocolError, ObservationTracker, parse_identity
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError, PreflightError
from inferyard.evidence.engine_capabilities import observation_sealed
from inferyard.evidence.native import (
    expected_prompt,
    observation_evidence,
    verify_completed_wire,
    verify_native,
    verify_sealed_request,
)
from inferyard.evidence.token_budgets import probe_budget, read_budgets
from inferyard.evidence.trial_evidence import TrialEvidence

_BUDGET_KEYS = frozenset("input_tokens output_budget template_prompt_sha256 source verification lab_token_budget".split())


def verify_lab(root, config, bundle, events, *, reads=None, _projection=False):
    """Return ``(verified, observation)``; the observation is the one already validated here."""
    reads = TrialEvidence(root, projection=_projection) if reads is None else reads
    if is_local(config):
        from inferyard.evidence.local_engines import verify_queue_events

        obs = observation_evidence(root, config, reads=reads)
        if obs is None:
            if any(e["event_type"] == "request_started" for e in events):
                raise EvidenceError("local_engine_observation_missing")
            return False, obs
        if _projection:
            raise EvidenceError("local_engine_projection_not_supported")
        verify_native(root, config, bundle, events, obs, reads=reads)
        verify_queue_events(root, config, events, reads=reads)
        return False, obs
    engine = config["engine"]["adapter"]
    if engine not in ("kvmem", "ninfer"):
        if any(e["event_type"] in ("lab_wire", "lab_usage") or "lab_snapshot" in e["data"] for e in events):
            raise EvidenceError("lab_evidence_requires_lab_engine")
        return False, observation_evidence(root, config, reads=reads)
    obs = observation_evidence(root, config, reads=reads)
    if obs and obs["mode"] == "native":
        if _projection:
            if any(e["event_type"] == "idle_observed" for e in events):
                raise EvidenceError("native_evidence_cannot_prove_engine_drain")
            return False, obs
        return verify_native(root, config, bundle, events, obs, reads=reads), obs
    starts = {e["request_id"]: e for e in events if e["event_type"] == "request_started"}
    if not reads.has_observation("service_properties"):
        if starts:
            raise EvidenceError("lab_identity_evidence_missing")
        return False, obs
    try:
        props = parse_identity(json_bytes(reads.observation("service_properties")), expected_engine=engine)
        if (
            props["build_id"] != config["engine"]["release"]
            or props["model"] != {k: config["model"][k] for k in ("kind", "sha256", "bytes")}
            or props["template_sha256"] != config["model"]["template_sha256"]
            or not all(props["capabilities"].values())
        ):
            raise EvidenceError("lab_identity_evidence_mismatch")
        return _verify(root, config, bundle, events, starts, props, reads=reads, _projection=_projection), obs
    except (LabProtocolError, KeyError, TypeError, ValueError) as exc:
        raise EvidenceError("lab_protocol_evidence_invalid") from exc


def _verify(root, config, bundle, events, starts, props, *, reads=None, _projection=False):
    instance = props["server_instance_id"]
    tracker, cases = ObservationTracker(instance), {c["case_id"]: c for c in bundle["cases"]}
    manifest = reads.manifest["files"] if reads.manifest is not None else None
    decoders, bodies, usage, released, ids = {}, {}, {}, set(), set()
    for event in events:
        key, kind, data = event["request_id"], event["event_type"], event["data"]
        if kind == "request_started":
            body = verify_sealed_request(reads, event, manifest, "lab_request_unsealed")
            rid = body.get("lab_request_id")
            if rid in ids or body.get("lab_server_instance_id") != instance:
                raise EvidenceError("lab_request_binding_mismatch")
            ids.add(rid)
            expected = {
                **request_body(config, expected_prompt(config, cases, event), stream=data["body"]["stream"]),
                "lab_request_id": rid, "lab_server_instance_id": instance,
                **({"cache_policy": "disabled", "reasoning_mode": config["generation"]["reasoning_mode"]} if "cache_policy" in body else {}),
            }
            if not values_equal(body, expected):
                raise EvidenceError("lab_request_differs_from_plan")
            bodies[key] = body
            decoders[key] = GenerationDecoder(rid, instance, streaming=body["stream"], t_send_ns=event["monotonic_ns"])
        elif kind == "lab_wire":
            if data["request_id"] != bodies[key]["lab_request_id"] or data["server_instance_id"] != instance:
                raise EvidenceError("lab_wire_binding_mismatch")
            try:
                if decoders[key] is not None:
                    decoders[key].feed(data["text"].encode("utf-8"), observed_ns=event["monotonic_ns"])
            except LabProtocolError:
                decoders[key] = None
        elif kind == "lab_usage":
            usage[key] = data
        elif not _projection and kind == "request_finished" and data["execution_state"] == "completed":
            verify_completed_wire(
                decoders[key], event, data, usage.get(key),
                invalid_reason="lab_completed_invalid_wire",
                terminal_reason="lab_wire_terminal_mismatch",
                usage_reason="lab_usage_evidence_mismatch",
            )
        elif kind == "idle_observed":
            snap = data.get("lab_snapshot")
            if snap is None:
                raise EvidenceError("lab_idle_snapshot_missing")
            tracker.accept_lifecycle(snap["lifecycle"])
            if (req := snap["request"]) is not None:
                tracker.accept_request(req)
                if key not in bodies or req["request_id"] != bodies[key]["lab_request_id"]:
                    raise EvidenceError("lab_release_binding_mismatch")
                if data["state"] == "idle":
                    released.add(key)
    if any(e["event_type"] == "run_stopped" and e["data"]["reason"] == "plan_finished" for e in events) and set(starts) != released:
        raise EvidenceError("lab_finished_without_release_evidence")
    if not _projection:
        verify_parameters(root, config, props, events, bodies, usage, manifest, reads=reads)
    return observation_sealed(reads, "service_properties", manifest)


def verify_parameters(root, config, props, events, bodies, usage, manifest, *, reads=None):
    reads = TrialEvidence(root) if reads is None else reads
    successful = any(e["event_type"] == "run_stopped" and e["data"]["reason"] in ("plan_finished", "check_only_no_formal_cases") for e in events)
    try:
        budgets = _budgets(root, config, props, manifest, required=successful, reads=reads)
        probes = [e for e in events if e["event_type"] == "request_finished" and e["phase"] == "probe" and e["data"]["execution_state"] == "completed"]
        if successful and reads.input("run")["kind"] == "check" and len(probes) != 2:
            raise EvidenceError("lab_parameter_probes_missing")
        for ev in probes:
            body = bodies[ev["request_id"]]
            stage = "stream" if body["stream"] else "ordinary"
            if not reads.has_observation("effective_parameters", stage=stage):
                if successful:
                    raise EvidenceError("lab_parameter_evidence_missing")
                continue
            if manifest is not None and not observation_sealed(reads, "effective_parameters", manifest, stage=stage):
                raise EvidenceError("lab_parameter_evidence_unsealed")
            evidence = reads.observation("effective_parameters", stage=stage)
            value = response(
                json_bytes(evidence["lab_parameters"]), props,
                {"request_id", "generation", "conditions", "auxiliary_routes"}, request_id=body["lab_request_id"],
            )
            validate_parameters(value, config)
            if not values_equal(evidence, effective_evidence(value, config)):
                raise EvidenceError("lab_parameter_evidence_mismatch")
            if budgets is None or usage[ev["request_id"]]["prompt_tokens"] != probe_budget(budgets)["input_tokens"]:
                raise EvidenceError("lab_template_usage_mismatch")
    except EvidenceError as exc:
        if str(exc) == "original_evidence_unsealed":
            raise EvidenceError("lab_parameter_evidence_unsealed") from exc
        raise
    except (PreflightError, KeyError, TypeError, ValueError) as exc:
        raise EvidenceError("lab_parameter_evidence_invalid") from exc


def _budgets(root, config, props, manifest, *, required, reads=None):
    _, budgets = read_budgets(root, config, reads.input("selection")["case_ids"], kind=reads.input("run")["kind"], manifest=manifest, reads=reads)
    if budgets is None:
        if required:
            raise EvidenceError("lab_token_budget_evidence_missing")
        return None
    for entry in budgets["entries"]:
        rec = entry["budget"]
        if type(rec) is not dict or set(rec) != _BUDGET_KEYS:
            raise EvidenceError("lab_token_budget_record_invalid")
        val = response(json_bytes(rec["lab_token_budget"]), props, {"input_tokens", "context_size", "template_sha256", "template_prompt_sha256"})
        validate_budget(val, config)
        expected = {
            "input_tokens": val["input_tokens"], "output_budget": config["generation"]["max_tokens"],
            "template_prompt_sha256": val["template_prompt_sha256"], "source": "/lab/v1/token-budget",
            "verification": "verified", "lab_token_budget": val,
        }
        if not values_equal(rec, expected):
            raise EvidenceError("lab_token_budget_evidence_mismatch")
    return budgets
