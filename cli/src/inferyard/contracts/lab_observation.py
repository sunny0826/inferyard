"""Strict parsers for the frozen lab_observation.v1 observation protocol (T0-A, ADR030)."""

from __future__ import annotations

from copy import deepcopy
from typing import Any

from inferyard.contracts.lab_observation_json import (
    ACTIVE_PHASES,
    ENGINES,
    MODEL_KINDS,
    PHASE_RANK,
    PROTOCOL,
    RANK_RELEASED,
    LabProtocolError,
    load_strict,
    require_bool,
    require_exact_keys,
    require_id32,
    require_int,
    require_object,
    require_sha256,
    require_str_enum,
)

__all__ = [
    "LabProtocolError",
    "ObservationTracker",
    "is_idle",
    "parse_cancel",
    "parse_identity",
    "parse_lifecycle",
    "parse_request",
]

IDENTITY_REASON = "lab_invalid_identity"
LIFECYCLE_REASON = "lab_invalid_lifecycle"
REQUEST_REASON = "lab_invalid_request"
CANCEL_REASON = "lab_invalid_cancel"
INSTANCE_REASON = "lab_instance_mismatch"
REQUEST_ID_REASON = "lab_request_mismatch"
REGRESSED_REASON = "lab_observation_regressed"

_IDENTITY_KEYS = frozenset("protocol server_instance_id engine build_id model template_sha256 capabilities".split())
_CAPABILITY_KEYS = frozenset("lifecycle request_cancel request_id token_budget effective_parameters".split())
_LIFECYCLE_KEYS = frozenset("protocol server_instance_id snapshot_seq poisoned active_total stages requests".split())
_REQUEST_ITEM_KEYS = frozenset(("request_id", "phase", "cancel_requested"))
_REQUEST_KEYS = frozenset("protocol server_instance_id snapshot_seq request_id phase cancel_requested outcome".split())
_CANCEL_KEYS = frozenset(("protocol", "server_instance_id", "request_id", "disposition"))
_CANCEL_DISPOSITIONS = frozenset(("accepted", "already_released"))
_CANCEL_ERRORS = frozenset("instance_mismatch duplicate_request_id request_not_found request_expired request_registry_full".split())
_OUTCOMES = frozenset(("completed", "failed", "cancelled"))
_MAX_ACTIVE_REQUESTS = 16


def _require(cond: bool, reason: str) -> None:
    if not cond:
        raise LabProtocolError(reason)


def parse_identity(raw: bytes, *, expected_engine: str) -> dict:
    _require(expected_engine in ENGINES, IDENTITY_REASON)
    data = require_object(load_strict(raw, IDENTITY_REASON), IDENTITY_REASON)
    require_exact_keys(data, _IDENTITY_KEYS, IDENTITY_REASON)
    _require(data["protocol"] == PROTOCOL and data["engine"] == expected_engine, IDENTITY_REASON)
    require_id32(data["server_instance_id"], IDENTITY_REASON)
    bid = data["build_id"]
    _require(type(bid) is str and 1 <= len(bid) <= 128 and all(0x20 <= ord(c) <= 0x7E for c in bid), IDENTITY_REASON)
    model = require_object(data["model"], IDENTITY_REASON)
    require_exact_keys(model, {"kind", "sha256", "bytes"}, IDENTITY_REASON)
    _require(model["kind"] == MODEL_KINDS[expected_engine], IDENTITY_REASON)
    require_sha256(model["sha256"], IDENTITY_REASON)
    require_int(model["bytes"], IDENTITY_REASON, minimum=1)
    if data["template_sha256"] is not None:
        require_sha256(data["template_sha256"], IDENTITY_REASON)
    caps = require_object(data["capabilities"], IDENTITY_REASON)
    require_exact_keys(caps, _CAPABILITY_KEYS, IDENTITY_REASON)
    for v in caps.values():
        require_bool(v, IDENTITY_REASON)
    return data


def _validate_lifecycle(data: Any) -> dict:
    data = require_object(data, LIFECYCLE_REASON)
    require_exact_keys(data, _LIFECYCLE_KEYS, LIFECYCLE_REASON)
    _require(data["protocol"] == PROTOCOL, LIFECYCLE_REASON)
    require_id32(data["server_instance_id"], LIFECYCLE_REASON)
    require_int(data["snapshot_seq"], LIFECYCLE_REASON, minimum=1)
    require_bool(data["poisoned"], LIFECYCLE_REASON)
    active_total = require_int(data["active_total"], LIFECYCLE_REASON)
    stages = require_object(data["stages"], LIFECYCLE_REASON)
    require_exact_keys(stages, ACTIVE_PHASES, LIFECYCLE_REASON)
    for count in stages.values():
        require_int(count, LIFECYCLE_REASON)
    reqs = data["requests"]
    _require(type(reqs) is list and len(reqs) <= _MAX_ACTIVE_REQUESTS, LIFECYCLE_REASON)
    seen, tally = set(), dict.fromkeys(ACTIVE_PHASES, 0)
    for item in reqs:
        item = require_object(item, LIFECYCLE_REASON)
        require_exact_keys(item, _REQUEST_ITEM_KEYS, LIFECYCLE_REASON)
        rid = require_id32(item["request_id"], LIFECYCLE_REASON)
        _require(rid not in seen, LIFECYCLE_REASON)
        seen.add(rid)
        tally[require_str_enum(item["phase"], ACTIVE_PHASES, LIFECYCLE_REASON)] += 1
        require_bool(item["cancel_requested"], LIFECYCLE_REASON)
    _require(active_total == len(reqs) and all(stages[p] == tally[p] for p in ACTIVE_PHASES), LIFECYCLE_REASON)
    return data


def parse_lifecycle(raw: bytes, *, expected_instance_id: str) -> dict:
    data = _validate_lifecycle(load_strict(raw, LIFECYCLE_REASON))
    _require(data["server_instance_id"] == expected_instance_id, INSTANCE_REASON)
    return data


def _validate_request(data: Any) -> dict:
    data = require_object(data, REQUEST_REASON)
    require_exact_keys(data, _REQUEST_KEYS, REQUEST_REASON)
    _require(data["protocol"] == PROTOCOL, REQUEST_REASON)
    require_id32(data["server_instance_id"], REQUEST_REASON)
    require_id32(data["request_id"], REQUEST_REASON)
    require_int(data["snapshot_seq"], REQUEST_REASON, minimum=1)
    require_bool(data["cancel_requested"], REQUEST_REASON)
    if data["phase"] == "released":
        require_str_enum(data["outcome"], _OUTCOMES, REQUEST_REASON)
    else:
        require_str_enum(data["phase"], ACTIVE_PHASES, REQUEST_REASON)
        _require(data["outcome"] is None, REQUEST_REASON)
    return data


def parse_request(raw: bytes, *, expected_instance_id: str, expected_request_id: str) -> dict:
    data = _validate_request(load_strict(raw, REQUEST_REASON))
    _require(data["server_instance_id"] == expected_instance_id, INSTANCE_REASON)
    _require(data["request_id"] == expected_request_id, REQUEST_ID_REASON)
    return data


def parse_cancel(raw: bytes, *, expected_instance_id: str, expected_request_id: str) -> dict:
    data = require_object(load_strict(raw, CANCEL_REASON), CANCEL_REASON)
    if set(data) == {"protocol", "error"}:
        _require(data["protocol"] == PROTOCOL, CANCEL_REASON)
        require_str_enum(data["error"], _CANCEL_ERRORS, CANCEL_REASON)
        return data
    require_exact_keys(data, _CANCEL_KEYS, CANCEL_REASON)
    _require(data["protocol"] == PROTOCOL, CANCEL_REASON)
    require_id32(data["server_instance_id"], CANCEL_REASON)
    require_id32(data["request_id"], CANCEL_REASON)
    _require(data["server_instance_id"] == expected_instance_id, INSTANCE_REASON)
    _require(data["request_id"] == expected_request_id, REQUEST_ID_REASON)
    require_str_enum(data["disposition"], _CANCEL_DISPOSITIONS, CANCEL_REASON)
    return data


def is_idle(snapshot: dict) -> bool:
    data = _validate_lifecycle(snapshot)
    return data["active_total"] == 0 and data["poisoned"] is False


class ObservationTracker:
    """Per-instance regression checks over lifecycle and request snapshots."""

    def __init__(self, instance_id: str):
        self._instance_id = require_id32(instance_id, INSTANCE_REASON)
        self._lifecycle: tuple[int, dict] | None = None
        self._requests: dict[str, tuple[int, dict]] = {}
        self._states: dict[str, list] = {}

    def _check_seq(self, prev: tuple[int, dict] | None, seq: int, data: dict) -> bool:
        if prev is not None:
            _require(seq >= prev[0] and (seq != prev[0] or data == prev[1]), REGRESSED_REASON)
            return seq != prev[0]
        return True

    def accept_lifecycle(self, snapshot: dict) -> None:
        data = _validate_lifecycle(snapshot)
        _require(data["server_instance_id"] == self._instance_id, INSTANCE_REASON)
        updated = self._check_seq(self._lifecycle, data["snapshot_seq"], data)
        for item in data["requests"]:
            self._advance(item["request_id"], PHASE_RANK[item["phase"]], item["cancel_requested"])
        if updated:
            self._lifecycle = (data["snapshot_seq"], deepcopy(data))

    def accept_request(self, snapshot: dict) -> None:
        data = _validate_request(snapshot)
        _require(data["server_instance_id"] == self._instance_id, INSTANCE_REASON)
        rid, seq = data["request_id"], data["snapshot_seq"]
        updated = self._check_seq(self._requests.get(rid), seq, data)
        rank = RANK_RELEASED if data["phase"] == "released" else PHASE_RANK[data["phase"]]
        self._advance(rid, rank, data["cancel_requested"])
        if updated:
            self._requests[rid] = (seq, deepcopy(data))

    def _advance(self, request_id: str, rank: int, cancel_requested: bool) -> None:
        state = self._states.get(request_id)
        if state is None:
            self._states[request_id] = [rank, cancel_requested]
            return
        _require(rank >= state[0] and not (state[1] and not cancel_requested), REGRESSED_REASON)
        state[0], state[1] = rank, cancel_requested
