"""Recompute local queue evidence against sealed process identity, without live IO."""

from __future__ import annotations

from typing import TYPE_CHECKING

from inferyard.adapters.engine_fit import FitTransportError, parse_json_body
from inferyard.adapters.lab_parameters import values_equal
from inferyard.adapters.local_engines.protocol import (
    VERSION_PATHS, models, omlx_models_status, queue, service,
)
from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES
from inferyard.errors import EvidenceError, PreflightError
from inferyard.evidence.trial_evidence import TrialEvidence
from inferyard.platforms.local_engines import validate_frozen_identity
from inferyard.platforms.local_engines.service import validate_binding

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

_KEYS = frozenset(
    {
        "definition", "family", "served_model", "binding", "source", "raw_metrics", "observation",
        "client_uncertain", "missing_reason",
    }
)


def _check_endpoint(endpoint, raw_metrics=None, *, match_body=False):
    if (
        endpoint["available"] is not True
        or endpoint["status_code"] != 200
        or endpoint["missing_reason"] is not None
        or (match_body and endpoint["body"] != raw_metrics)
    ):
        raise EvidenceError("local_engine_queue_source_mismatch")


def _verify_omlx_bound(
    endpoints: JSONRecord, config: JSONRecord, payload: JSONRecord
) -> None:
    served = str(config["engine"]["served_model"])
    _check_endpoint(endpoints["/health"])
    _check_endpoint(endpoints["/v1/models/status"])
    omlx_models_status(
        str(endpoints["/v1/models/status"]["body"]),
        served,
        str(config["model"]["local_path"]),
        resolve_local=False,
    )
    queue("omlx", served, None, payload)


def _bound(reads: TrialEvidence, config: JSONRecord) -> JSONRecord:
    identity = reads.observation("identity")
    local = identity["local_engine"]
    validate_frozen_identity(config, local, files=identity["files"])
    binding = local["binding"]
    validate_binding(binding, config)
    capability = reads.observation("engine_capabilities")
    family, served = str(config["engine"]["family"]), str(config["engine"]["served_model"])
    if (
        capability["definition"] != "local-engine-observation.v1"
        or capability["family"] != family
        or capability["mode"] != "native"
    ):
        raise EvidenceError("local_engine_capability_binding_mismatch")
    endpoints = capability["endpoints"]
    models(endpoints["/v1/models"]["body"], served, family=family)
    props = reads.observation("service_properties")
    payload = parse_json_body(endpoints[VERSION_PATHS[family]]["body"])
    health = (
        parse_json_body(endpoints["/health"]["body"])
        if family in (*STRATA_SERVER_FAMILIES, "omlx")
        else None
    )
    expected_pid = int(binding["service"]["pid"]) if family == "omlx" else None
    verified = service(
        family, payload, config, sources=None, health=health, expected_pid=expected_pid
    )
    if family == "omlx":
        _verify_omlx_bound(endpoints, config, payload)
    if not values_equal(props, {"service": verified, "observation": capability}):
        raise EvidenceError("local_engine_service_evidence_mismatch")
    return binding["service"]


def _allowed_queue_sources(family: str) -> tuple[str, ...]:
    if family == "omlx":
        return ("/api/status",)
    if family in STRATA_SERVER_FAMILIES:
        return ("/metrics/prometheus", "/status")
    return ("/metrics",)


def _verify_snapshot_fields(
    snapshot: JSONRecord, config: JSONRecord, binding: JSONRecord
) -> None:
    family = config["engine"]["family"]
    invalid = (
        set(snapshot) != _KEYS
        or snapshot["definition"] != "local-engine-queue.v1"
        or snapshot["family"] != family
        or snapshot["served_model"] != config["engine"]["served_model"]
        or not values_equal(snapshot["binding"], binding)
        or snapshot["source"] not in _allowed_queue_sources(family)
        or type(snapshot["client_uncertain"]) is not bool
    )
    if invalid:
        raise EvidenceError("local_engine_queue_binding_mismatch")


def _recompute_strata_queue(
    data: JSONRecord, snapshot: JSONRecord, family: str
) -> JSONRecord:
    source = snapshot["source"]
    endpoint = data["signals"][source]
    _check_endpoint(endpoint, snapshot["raw_metrics"], match_body=(source == "/metrics/prometheus"))
    if source == "/metrics/prometheus":
        return queue(family, snapshot["served_model"], snapshot["raw_metrics"], None)
    prom = data["signals"].get("/metrics/prometheus")
    invalid_prom = (
        not isinstance(prom, dict)
        or prom.get("available") is not None
        or prom.get("body") is not None
        or not isinstance(prom.get("missing_reason"), str)
        or not prom["missing_reason"].strip()
        or snapshot["raw_metrics"] is not None
    )
    if invalid_prom:
        raise EvidenceError("local_engine_queue_source_mismatch")
    return queue(family, snapshot["served_model"], None, parse_json_body(endpoint["body"]))


def _recompute_queue_observation(
    data: JSONRecord, snapshot: JSONRecord, family: str, observed: JSONRecord
) -> JSONRecord:
    if family in STRATA_SERVER_FAMILIES:
        return _recompute_strata_queue(data, snapshot, family)
    if family == "omlx":
        endpoint = data["signals"]["/api/status"]
        _check_endpoint(endpoint)
        if snapshot["raw_metrics"] is not None:
            raise EvidenceError("local_engine_queue_source_mismatch")
        return queue(family, snapshot["served_model"], None, parse_json_body(endpoint["body"]))
    parsed = queue(family, snapshot["served_model"], snapshot["raw_metrics"], observed)
    _check_endpoint(data["signals"]["/metrics"], snapshot["raw_metrics"], match_body=True)
    return parsed


def _snapshot(data: JSONRecord, config: JSONRecord, binding: JSONRecord) -> tuple[bool, bool]:
    if (
        data.get("scope") != "native_endpoints"
        or data.get("missing_reason") != "native_lifecycle_unavailable"
    ):
        raise EvidenceError("native_evidence_cannot_prove_engine_drain")
    snapshot = data["signals"]["queue_snapshot"]
    _verify_snapshot_fields(snapshot, config, binding)
    observed = snapshot["observation"]
    if observed is None:
        if (
            snapshot["missing_reason"] != "local_engine_queue_unverified"
            or snapshot["client_uncertain"] is not True
        ):
            raise EvidenceError("local_engine_queue_missing_reason")
        return False, True
    if snapshot["missing_reason"] is not None:
        raise EvidenceError("local_engine_queue_missing_reason")
    parsed = _recompute_queue_observation(data, snapshot, config["engine"]["family"], observed)
    if not values_equal(parsed, observed):
        raise EvidenceError("local_engine_queue_reconstruction_mismatch")
    uncertain = bool(snapshot["client_uncertain"])
    return bool(parsed["idle"]) and not uncertain, uncertain


def verify_queue_events(root, config, events, reads=None):
    reads = reads if reads is not None else TrialEvidence(root)
    if config["engine"]["adapter"] != "local_openai_v1":
        raise EvidenceError("local_engine_profile_required")
    try:
        binding = _bound(reads, config)
        receipts = set(reads.observation_keys("native_clean_receipt", stage="client_complete"))
        ready = poisoned = finished = False
        active = last = None
        completed, post_ready = set(), set()
        for event in events:
            kind, key, data = event["event_type"], event["request_id"], event["data"]
            if kind == "native_observed":
                observed_ready, uncertain = _snapshot(data, config, binding)
                if (poisoned or active is not None) and not uncertain:
                    raise EvidenceError("local_engine_uncertainty_erased")
                poisoned |= uncertain
                if key is None:
                    ready = observed_ready
                elif key != last or active is not None:
                    raise EvidenceError("local_engine_queue_request_mismatch")
                elif observed_ready:
                    if key not in completed:
                        raise EvidenceError("local_engine_failed_request_cleaned")
                    post_ready.add(key)
            elif kind == "request_started":
                if not ready or poisoned or active is not None:
                    raise EvidenceError("local_engine_request_without_queue_admission")
                if last is not None and (last not in post_ready or last not in receipts):
                    raise EvidenceError("local_engine_request_before_clean_receipt")
                ready, active = False, key
            elif kind == "request_finished":
                if active != key:
                    raise EvidenceError("local_engine_queue_request_mismatch")
                active, last = None, key
                if data["execution_state"] == "completed":
                    completed.add(key)
                else:
                    poisoned = True
            elif kind in ("idle_observed", "lab_wire"):
                raise EvidenceError("native_evidence_cannot_prove_engine_drain")
            elif kind == "run_stopped" and data["reason"] == "plan_finished":
                finished = True
        if receipts != post_ready or (finished and (completed != post_ready or active is not None)):
            raise EvidenceError("local_engine_queue_receipt_mismatch")
    except (KeyError, TypeError, ValueError, FitTransportError, PreflightError) as exc:
        raise EvidenceError("local_engine_queue_evidence_invalid") from exc
    return False
