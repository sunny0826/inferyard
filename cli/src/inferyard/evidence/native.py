"""Offline reconstruction of release-binary responses, clean receipts, and shared wire checks."""

from __future__ import annotations

import hashlib
from collections.abc import Mapping
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.adapters.lab_parameters import values_equal
from inferyard.adapters.native_observation import OpenAIGenerationDecoder
from inferyard.adapters.requests import request_body
from inferyard.contracts.engine_profiles import LOCAL_OBSERVATION, is_local
from inferyard.contracts.json_digest import is_hex
from inferyard.contracts.lab_observation_json import LabProtocolError
from inferyard.contracts.schemas_observation import OBSERVATION
from inferyard.contracts.validation import validate_value
from inferyard.errors import ContractError, EvidenceError
from inferyard.evidence.trial_evidence import observation_sealed, TrialEvidence

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

_USAGE_FIELDS = (
    "prompt_tokens", "completion_tokens", "cached_tokens", "reasoning_tokens",
    "usage_missing_reasons",
)


def clean_receipt_name(key):
    return "client-http-clean-" + hashlib.sha256(key.encode()).hexdigest() + ".json"


def verify_clean_receipts(root, events, client_ids, manifest, *, reads=None, allow_pending=False):
    reads = reads if reads is not None else TrialEvidence(root)
    completed = {
        e["request_id"]: e
        for e in events
        if e["event_type"] == "request_finished" and e["data"]["execution_state"] == "completed"
    }
    actual = set(reads.observation_keys("native_clean_receipt", stage="client_complete"))
    if actual - completed.keys():
        raise EvidenceError("native_clean_receipt_inventory_mismatch")
    for key, event in completed.items():
        if key not in actual:
            if reads.layout_version == 1 or allow_pending:
                continue
            raise EvidenceError("native_clean_receipt_missing")
        if manifest is not None and not observation_sealed(
            reads, "native_clean_receipt", manifest, stage="client_complete", key=key
        ):
            raise EvidenceError("native_clean_receipt_unsealed")
        receipt = reads.observation("native_clean_receipt", stage="client_complete", key=key)
        if type(receipt) is not dict:
            raise EvidenceError("native_clean_receipt_binding_mismatch")
        expected = {
            "run_id": event["run_id"], "request_id": key,
            "client_request_id": client_ids[key]["id"], "dirty_token": receipt.get("dirty_token"),
            "completion_scope": "client_http",
            "basis": "validated_http_response_and_closed_context",
            "finish_reason": event["data"]["raw_finish_reason"],
            "missing_reason": "native_lifecycle_unavailable",
        }
        if receipt != expected or not is_hex(receipt.get("dirty_token"), 32):
            raise EvidenceError("native_clean_receipt_binding_mismatch")


def expected_prompt(config, cases, event):
    return (
        cases[event["data"]["case_id"]]["prompt"]
        if event["phase"] == "formal"
        else config["execution"][event["phase"] + "_prompt"]
    )


def verify_sealed_request(reads, event, manifest, unsealed_reason):
    if manifest is not None and reads.request_reference(event)["path"] not in manifest:
        raise EvidenceError(unsealed_reason)
    return reads.request_body(event)


def verify_completed_wire(
    decoder, event, data, recorded_usage, *, invalid_reason, terminal_reason, usage_reason, catch=False
):
    if decoder is None:
        raise EvidenceError(invalid_reason)
    try:
        result = decoder.finish(observed_ns=event["monotonic_ns"])
    except LabProtocolError as exc:
        if catch:
            raise EvidenceError(invalid_reason) from exc
        raise
    if (
        any(result[f] != data[f] for f in ("content", "reasoning", "completion_tokens"))
        or result["finish_reason"] != data["raw_finish_reason"]
    ):
        raise EvidenceError(terminal_reason)
    if recorded_usage != {f: result[f] for f in _USAGE_FIELDS}:
        raise EvidenceError(usage_reason)


def _validate_observation_identity(value: JSONRecord, config: JSONRecord) -> None:
    try:
        validate_value(value, OBSERVATION, "engine_observation")
    except ContractError as exc:
        raise EvidenceError("engine_observation_invalid") from exc
    if value.get("engine") != config["engine"]["adapter"] or value.get("mode") not in (
        "lab", "native",
    ):
        raise EvidenceError("engine_observation_binding_mismatch")
    if is_local(config) and (
        value.get("definition") != LOCAL_OBSERVATION
        or value.get("family") != config["engine"]["family"]
    ):
        raise EvidenceError("engine_observation_binding_mismatch")


def _validate_observation_manifest_and_mode(
    value: JSONRecord, config: JSONRecord, reads: TrialEvidence
) -> None:
    if reads.manifest is not None:
        manifest = reads.manifest
        if (
            not observation_sealed(reads, "engine_capabilities", manifest["files"])
            or manifest.get("engine_observation") != value
        ):
            raise EvidenceError("engine_observation_manifest_mismatch")
    if value["mode"] != "native":
        return
    if value["request_id_scope"] != "client_only" or value["native_cancel"]["value"] is not None:
        raise EvidenceError("native_evidence_cannot_prove_engine_drain")
    if config["engine"].get("observation_mode") == "lab_required":
        raise EvidenceError("required_lab_observation_missing")


def _validate_observation_endpoints(endpoints: Mapping[str, JSONRecord]) -> None:
    for record in endpoints.values():
        if record["available"] is True:
            invalid_ok = (
                record["status_code"] != 200
                or record["missing_reason"] is not None
                or type(record["body"]) is not str
            )
            if invalid_ok:
                raise EvidenceError("native_endpoint_evidence_invalid")
        elif record["available"] is not None or not record["missing_reason"]:
            raise EvidenceError("native_missing_reason_required")


def observation_evidence(
    root: str | Path, config: JSONRecord, *, reads: TrialEvidence | None = None
) -> JSONRecord | None:
    reads = reads if reads is not None else TrialEvidence(root)
    try:
        value = reads.observation("engine_capabilities")
    except EvidenceError as exc:
        if str(exc) == "original_evidence_unsealed":
            raise EvidenceError("engine_observation_manifest_mismatch") from exc
        raise
    if value is None:
        if (
            reads.layout_version == 2
            and (reads.manifest or {}).get("engine_observation") is not None
        ):
            raise EvidenceError("engine_observation_manifest_mismatch")
        return None
    _validate_observation_identity(value, config)
    _validate_observation_manifest_and_mode(value, config, reads)
    _validate_observation_endpoints(value["endpoints"])
    return value


def verify_native(root, config, bundle, events, observation, *, reads=None):
    del observation
    reads = reads if reads is not None else TrialEvidence(root)
    cases = {case["case_id"]: case for case in bundle["cases"]}
    decoders, usages, ids = {}, {}, set()
    manifest = reads.manifest["files"] if reads.manifest is not None else None
    for event in events:
        key, kind, data = event["request_id"], event["event_type"], event["data"]
        if kind == "request_started":
            body = verify_sealed_request(reads, event, manifest, "native_request_unsealed")
            expected = request_body(
                config, expected_prompt(config, cases, event), stream=data["body"]["stream"]
            )
            if not values_equal(body, expected):
                raise EvidenceError("native_request_differs_from_plan")
            decoders[key] = OpenAIGenerationDecoder(
                "0" * 32, "0" * 32, streaming=expected["stream"], t_send_ns=event["monotonic_ns"]
            )
        elif kind == "native_wire":
            identifier = data["client_request_id"]
            if key not in decoders:
                raise EvidenceError("native_wire_without_start")
            if key not in usages or "id" not in usages[key]:
                if identifier in ids:
                    raise EvidenceError("native_client_id_reused")
                ids.add(identifier)
                usages.setdefault(key, {})["id"] = identifier
            if usages[key]["id"] != identifier:
                raise EvidenceError("native_wire_client_id_changed")
            try:
                if decoders[key] is not None:
                    decoders[key].feed(data["text"].encode(), observed_ns=event["monotonic_ns"])
            except LabProtocolError:
                decoders[key] = None
        elif kind == "lab_usage":
            usages.setdefault(key, {})["usage"] = data
        elif kind == "request_finished" and data["execution_state"] == "completed":
            verify_completed_wire(
                decoders.get(key), event, data, usages[key].get("usage"),
                invalid_reason="native_completed_invalid_wire",
                terminal_reason="native_wire_terminal_mismatch",
                usage_reason="native_usage_evidence_mismatch", catch=True,
            )
        elif kind in ("idle_observed", "lab_wire"):
            raise EvidenceError("native_evidence_cannot_prove_engine_drain")
    verify_clean_receipts(
        root, events, usages, manifest, reads=reads, allow_pending=is_local(config)
    )
    return False
