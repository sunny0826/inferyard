"""Offline proofs for frozen fixed-output and prefix-reuse request sequences."""

from inferyard.adapters.requests import request_body
from inferyard.contracts.cache_execution import request_value, validate_inputs
from inferyard.contracts.fixed_output import enabled
from inferyard.errors import EvidenceError, PreflightError
from inferyard.evidence.engine_capabilities import bound_capabilities, observation_sealed
from inferyard.evidence.native import expected_prompt, verify_sealed_request
from inferyard.evidence.trial_evidence import TrialEvidence


def verify_probe(effective, response, target):
    try:
        slots = effective["slots"]
        params = slots[0]["params"]
        known = (
            len(slots) == 1
            and params.get("ignore_eos") is True
            and type(params.get("max_tokens")) is int
            and params["max_tokens"] == target
            and response["execution_state"] == "completed"
            and response["raw_finish_reason"] == "length"
            and type(response.get("completion_tokens")) is int
            and response["completion_tokens"] == target
            and response.get("token_source") == "endpoint.usage"
            and response.get("token_scope") == "completion_tokens"
        )
    except KeyError, TypeError, IndexError:
        known = False
    if not known:
        raise PreflightError("strict_output_probe_not_verified")
    return {
        "definition": "strict_fixed_output.v1",
        "target_tokens": target,
        "ignore_eos": True,
        "source": "slots.params+probe.usage",
        "stop_scope": "empty_request_stop_not_exposed_by_slots",
    }


def expected_body(workload, config, cases, event, ordinal, *, strict, memo):
    """One frozen request body per request, shared by the strict and cache proofs."""
    key = (event["request_id"], strict)
    if key not in memo:
        prompt = expected_prompt(config, cases, event)
        expected = request_body(config, prompt, stream=event["data"]["body"]["stream"])
        if strict:
            expected["ignore_eos"] = True
        if "cache_protocol" in workload:
            expected["cache_prompt"] = request_value(config, event["phase"], ordinal)
            expected["n_cache_reuse"] = 0
        memo[key] = expected
    return memo[key]


def _require_prism_engine(root, manifest, reads, capabilities, *, unsealed_reason, unverified_reason):
    if manifest is not None and not observation_sealed(reads, "service_properties", manifest):
        raise EvidenceError(unsealed_reason)
    if capabilities is None:
        capabilities = bound_capabilities(root, manifest, reads=reads)
    if not capabilities.prism_definition:
        raise EvidenceError(unverified_reason)


def verify_execution(
    root, workload, config, bundle, events, *, capabilities=None, reads=None, expected_bodies=None
):
    """Rebuild request/parameter binding independently of cached summary flags."""
    strict = enabled(workload)
    starts = [e for e in events if e["event_type"] == "request_started"]
    reads = reads if reads is not None else TrialEvidence(root)
    manifest = reads.manifest["files"] if reads.manifest is not None else None
    cases = {c["case_id"]: c for c in bundle["cases"]}
    memo = {} if expected_bodies is None else expected_bodies
    for ordinal, event in enumerate(starts, 1):
        try:
            body = reads.request_body(event)
        except EvidenceError as exc:
            if not (
                not strict
                and reads.layout_version == 1
                and "messages_sha256" not in event["data"]["body"]
                and str(exc) == "request_snapshot_missing"
            ):
                raise
            body = None
        if not strict:
            if body is not None and body.get("ignore_eos") is True:
                raise EvidenceError("strict_output_request_without_frozen_mode")
            continue
        if manifest is not None and reads.request_reference(event)["path"] not in manifest:
            raise EvidenceError("strict_output_request_unsealed")
        if body != expected_body(workload, config, cases, event, ordinal, strict=True, memo=memo):
            raise EvidenceError("strict_output_request_differs_from_frozen_protocol")
    if not strict or not any(e["phase"] == "formal" for e in starts):
        return
    _require_prism_engine(
        root,
        manifest,
        reads,
        capabilities,
        unsealed_reason="strict_output_engine_evidence_unsealed",
        unverified_reason="strict_output_engine_unverified",
    )
    probes = [e for e in starts if e["phase"] == "probe"]
    if not probes:
        return
    ends = {e["request_id"]: e["data"] for e in events if e["event_type"] == "request_finished"}
    for stream in (False, True):
        matching = [e for e in probes if e["data"]["body"]["stream"] is stream]
        stage = "stream" if stream else "ordinary"
        if len(matching) != 1 or (
            manifest is not None
            and not observation_sealed(reads, "effective_parameters", manifest, stage=stage)
        ):
            raise EvidenceError("strict_output_probe_evidence_missing")
        try:
            verify_probe(
                reads.observation("effective_parameters", stage=stage),
                ends.get(matching[0]["request_id"], {}),
                workload["output_budget_tokens"],
            )
        except PreflightError as exc:
            raise EvidenceError("strict_output_probe_evidence_invalid") from exc


def verify_cache_execution(
    root, workload, config, bundle, events, *, capabilities=None, reads=None, expected_bodies=None
):
    """Offline proof of the frozen prefix-reuse request sequence."""
    if "cache_protocol" not in workload:
        return
    validate_inputs(workload, config)
    starts = [e for e in events if e["event_type"] == "request_started"]
    if not starts:
        return
    reads = reads if reads is not None else TrialEvidence(root)
    manifest = reads.manifest["files"] if reads.manifest is not None else None
    memo = {} if expected_bodies is None else expected_bodies
    cases = {c["case_id"]: c for c in bundle["cases"]}
    _require_prism_engine(
        root,
        manifest,
        reads,
        capabilities,
        unsealed_reason="cache_protocol_engine_unsealed",
        unverified_reason="cache_protocol_engine_unverified",
    )
    first = starts[0]
    has_probes = first["phase"] == "probe"
    if has_probes and first["data"]["body"]["stream"] is not False:
        raise EvidenceError("cache_protocol_initial_probe_missing")
    ends = {e["request_id"]: e["data"] for e in events if e["event_type"] == "request_finished"}
    if (
        has_probes
        and len(starts) > 1
        and ends.get(first["request_id"], {}).get("execution_state") != "completed"
    ):
        raise EvidenceError("cache_protocol_initial_probe_not_completed")
    probe_count = 2 if has_probes else 0
    warmup_end = probe_count + config["execution"]["warmup_count"]
    for ordinal, event in enumerate(starts, 1):
        phase = "probe" if ordinal <= probe_count else "warmup" if ordinal <= warmup_end else "formal"
        expected_stream = ordinal != 1 if has_probes else True
        if event["phase"] != phase or event["data"]["body"]["stream"] is not expected_stream:
            raise EvidenceError("cache_protocol_request_sequence_mismatch")
        if (
            phase != "formal"
            and ordinal < len(starts)
            and ends.get(event["request_id"], {}).get("execution_state") != "completed"
        ):
            raise EvidenceError("cache_protocol_continued_after_unsuccessful_request")
        body = verify_sealed_request(reads, event, manifest, "cache_protocol_request_unsealed")
        if body.get("cache_prompt") is not request_value(config, event["phase"], ordinal):
            raise EvidenceError("cache_protocol_request_policy_mismatch")
        if body != expected_body(
            workload, config, cases, event, ordinal, strict=enabled(workload), memo=memo
        ):
            raise EvidenceError("cache_protocol_request_differs_from_plan")
