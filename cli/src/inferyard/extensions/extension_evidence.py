"""Separate sealed extension packets and offline reports; never forge serial trials."""

import time
from datetime import UTC, datetime

from inferyard.contracts.json_digest import digest
from inferyard.contracts.schemas import IDENTIFIER, LABEL, NAT, POS, obj
from inferyard.contracts.validation import validate_document, validate_value
from inferyard.errors import EvidenceError, UnsupportedFormat
from inferyard.evidence.storage import EvidenceStore, local_file, read_json, read_jsonl, sha256_file, verify_manifest
from inferyard.extensions.closed_concurrency import reduce_closed
from inferyard.extensions.native_tools import reduce_tools
from inferyard.extensions.total_observer_control import assess_total
from inferyard.provenance import tool_source_hash

_EVENT_SPEC = obj({
    "definition": {"type": "string", "const": "extension_event.v1"},
    "run_id": IDENTIFIER, "seq": POS, "clock_id": LABEL, "phase": LABEL,
    "event_type": LABEL, "request_id": {"type": ["string", "null"]},
    "data": {"type": "object"}, "monotonic_ns": NAT, "utc": LABEL,
})
_SYNC_EVENTS = frozenset({"request_started", "request_finished", "tool_terminal", "control_checkpoint"})


class ExtensionJournal(EvidenceStore):
    def event(self, event_type, phase, request_id, data, *, monotonic_ns=None):
        seq = self._seq["events.jsonl"] + 1
        value = {
            "definition": "extension_event.v1", "run_id": self.run_id, "seq": seq, "clock_id": self.clock_id,
            "phase": phase, "event_type": event_type, "request_id": request_id, "data": data,
            "monotonic_ns": time.monotonic_ns() if monotonic_ns is None else monotonic_ns,
            "utc": datetime.now(UTC).isoformat(),
        }
        validate_value(value, _EVENT_SPEC, "extension_event")
        self._append("events.jsonl", value, sync=event_type in _SYNC_EVENTS)
        self._seq["events.jsonl"] = seq
        return value

    def sample(self, sample):
        self.append_sample(sample, experiment_id="extension", trial_id=self.run_id)


def reduce_packet(packet):
    if not isinstance(packet, dict) or set(packet) - {"spec", "rows", "evidence_kind", "guard", "client_capacity"} or not {"spec", "rows", "evidence_kind"} <= packet.keys():
        raise EvidenceError("extension_packet_fields_invalid")
    spec, kind = packet["spec"], packet["evidence_kind"]
    defn = spec.get("definition")
    if defn == "conditional_events.v1":
        from inferyard.evidence.conditional_events import reduce_import

        return reduce_import(spec, packet["rows"], evidence_kind=kind)
    if defn == "closed_concurrency.v1":
        return reduce_closed(spec, packet["rows"], evidence_kind=kind, client_capacity=packet.get("client_capacity"))
    if defn == "native_tools.v1":
        return reduce_tools(spec, packet["rows"], evidence_kind=kind)
    if defn in ("total_observer_control.v1", "total_observer_control.v2"):
        return assess_total(spec, packet["rows"], packet.get("guard", {}), evidence_kind=kind)
    raise EvidenceError("extension_definition_not_supported")


def save_packet(out, packet, *, origin="offline_fixture"):
    summary, store = reduce_packet(packet), ExtensionJournal(out)
    try:
        store.snapshot("run.json", {"kind": "extension_packet.v2", "origin": origin, "tool_source_sha256": tool_source_hash(), "evidence_kind": packet["evidence_kind"]})
        store.snapshot("packet.json", packet)
        store.snapshot("summary.json", summary)
        store.seal()
    finally:
        store.close()
    return store.path, summary


def verify_control_rows(root, packet, *, verified_trials=None):
    from inferyard.analysis.ledger import read_trial
    from inferyard.extensions.total_control_runtime import formal_requests_from_events, projected_arm_requests

    spec, guard = packet["spec"], packet["guard"]
    trial_plan = read_json(local_file(root, "measurement-plan.json"))
    validate_document("plan", trial_plan)
    if trial_plan["plan_sha256"] != spec["trial_plan_sha256"]:
        raise EvidenceError("total_control_saved_plan_mismatch")
    samples, issues = read_jsonl(local_file(root, "guardian.jsonl"))
    if issues or samples != guard["samples"]:
        raise EvidenceError("total_control_guard_raw_samples_mismatch")
    children, expected_children = read_json(local_file(root, "child-evidence.json")), []
    for arm in packet["rows"]:
        if arm["mode"] == "on":
            path = local_file(root, arm["trial_path"])
            if sha256_file(path / "manifest.json") != arm["trial_manifest_sha256"]:
                raise EvidenceError("total_control_trial_manifest_mismatch")
            meta = {}
            data = read_trial(path, metadata=meta)
            if data["plan"] != trial_plan:
                raise EvidenceError("total_control_trial_source_or_plan_mismatch")
            if verified_trials is not None:
                verified_trials[arm["trial_path"]] = (data, meta)
            rows, inputs = data["requests"], data
            expected_children.append({"path": arm["trial_path"], "manifest_sha256": arm["trial_manifest_sha256"]})
        else:
            base = read_json(local_file(root, arm["baseline_path"]))
            if base.get("definition") != "trial_control_baseline.v1" or base["snapshots"].get("plan.json") != trial_plan or base["clock_id"] != guard["clock_id"]:
                raise EvidenceError("total_control_baseline_binding_mismatch")
            rows = formal_requests_from_events(base["events"])
            if rows != base["requests"]:
                raise EvidenceError("total_control_baseline_raw_requests_mismatch")
            inputs = {"config": base["snapshots"]["config.frozen.json"], "bundle": base["snapshots"]["bundle.json"]}
        if any(digest(inputs[k]) != spec[f"{k}_sha256"] for k in ("config", "bundle")):
            raise EvidenceError("total_control_arm_frozen_inputs_mismatch")
        if any(type(r.get("t_send_ns")) is not int or type(r.get("t_terminal_ns")) is not int or not arm["begin_ns"] <= r["t_send_ns"] < r["t_terminal_ns"] <= arm["after_close_ns"] for r in rows):
            raise EvidenceError("total_control_request_clock_outside_arm")
        if projected_arm_requests(rows) != arm["requests"]:
            raise EvidenceError("total_control_arm_requests_do_not_replay")
    if sorted(children, key=lambda r: r["path"]) != sorted(expected_children, key=lambda r: r["path"]):
        raise EvidenceError("total_control_child_inventory_mismatch")


def verify_packet(path, *, verified_trials=None):
    if verify_manifest(path):
        raise EvidenceError("extension_packet_unsealed_or_derived_damaged")
    run, packet = read_json(path / "run.json"), read_json(path / "packet.json")
    kind = run.get("kind")
    if kind not in ("extension_packet.v1", "extension_packet.v2") or run.get("evidence_kind") != packet.get("evidence_kind"):
        raise EvidenceError("extension_packet_origin_mismatch")
    if packet.get("evidence_kind") == "live":
        for bad, reason in (
            (run.get("origin") != "live_driver", "extension_live_origin_unverified"),
            (read_json(path / "plan.json").get("spec") != packet.get("spec"), "extension_live_plan_binding_mismatch"),
            (read_json(path / "identity.json").get("verification") != "verified", "extension_live_identity_unverified"),
        ):
            if bad:
                raise EvidenceError(reason)
        for child in read_json(path / "child-evidence.json"):
            root = local_file(path, child["path"])
            if sha256_file(root / "manifest.json") != child["manifest_sha256"] or verify_manifest(root):
                raise EvidenceError("extension_child_observer_evidence_changed")
        if packet["spec"]["definition"] == "total_observer_control.v2":
            verify_control_rows(path, packet, verified_trials=verified_trials)
    summary = reduce_packet(packet)
    if summary != read_json(path / "summary.json"):
        raise EvidenceError("extension_packet_does_not_replay")
    if kind == "extension_packet.v1":
        raise UnsupportedFormat("extension packet", "extension_packet.v1", ["extension_packet.v2"])
    return summary
