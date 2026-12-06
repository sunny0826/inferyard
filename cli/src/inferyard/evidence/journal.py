"""Append-only trial evidence; never reopen or mutate a prior run."""

import base64
import time

from inferyard import SCHEMA_VERSION, __version__
from inferyard._io import now_iso, sha256_bytes
from inferyard.contracts.engine_profiles import observes_before_idle
from inferyard.contracts.json_digest import digest
from inferyard.contracts.validation import json_bytes, validate_document
from inferyard.errors import ContractError, EvidenceError
from inferyard.evidence.observations import MULTI_STAGE, validate_query
from inferyard.evidence.storage import EvidenceStore, atomic_bytes
from inferyard.provenance import tool_source_hash
from inferyard.runtime.live_events import emit_live_event

_LAYOUT2_LOGS = ("observations.jsonl", "request-bodies.jsonl", "events.jsonl", "memory.jsonl", "environment.jsonl", "schedule.jsonl")


class RunRecords:
    def _initialize_records(self, config):
        self._record_adapter = config["engine"]["adapter"]
        self._observation_slots, self._observation_seq = {}, 0
        self._prepared_requests, self._prepared_ordinal = {}, 0

    def observe(self, kind, payload, *, stage, key=None):
        self._ensure_writable()
        cleaned = self.redactor.clean(payload) if self.redactor.secrets else payload
        try:
            row = {
                "schema_version": SCHEMA_VERSION, "evidence_layout_version": 2,
                "run_id": self.run_id, "trial_id": self.trial_id, "seq": self._observation_seq + 1,
                "kind": kind, "stage": stage, "key": key, "clock_id": self.clock_id,
                "monotonic_ns": time.monotonic_ns(), "utc": now_iso(),
                "payload": cleaned, "payload_sha256": digest(cleaned),
            }
            validate_document("observation_record", row)
        except (ValueError, ContractError) as exc:
            raise EvidenceError("invalid_observation_record") from exc
        if kind == "service_properties" and stage != ("pre_idle" if observes_before_idle(self._record_adapter) else "post_idle"):
            raise EvidenceError("service_properties_stage_mismatch")
        slot = (kind, stage if kind in MULTI_STAGE else None, key)
        if slot in self._observation_slots:
            raise EvidenceError("duplicate_observation_slot")
        self._publish_observation(row)
        self._observation_slots[slot], self._observation_seq = stage, row["seq"]

    def has_observation(self, kind, *, stage=None, key=None):
        validate_query(kind, stage, key)
        slot = (kind, stage if kind in MULTI_STAGE else None, key)
        if stage is None and kind in MULTI_STAGE:
            return any(saved[0] == kind and saved[2] == key for saved in self._observation_slots)
        return slot in self._observation_slots and (stage is None or self._observation_slots[slot] == stage)

    def prepare_request(self, request_id, phase, ordinal, body):
        self._ensure_writable()
        cleaned = self.redactor.clean(body) if self.redactor.secrets else body
        try:
            row = {
                "schema_version": SCHEMA_VERSION, "evidence_layout_version": 2,
                "run_id": self.run_id, "trial_id": self.trial_id, "request_id": request_id,
                "phase": phase, "ordinal": ordinal, "body": cleaned, "body_sha256": digest(cleaned),
            }
            validate_document("prepared_request", row)
        except (ValueError, ContractError) as exc:
            raise EvidenceError("invalid_prepared_request") from exc
        if request_id in self._prepared_requests or ordinal <= self._prepared_ordinal:
            raise EvidenceError("duplicate_or_misordered_prepared_request")
        self._publish_prepared(row)
        self._prepared_requests[request_id] = (phase, ordinal, digest(cleaned["messages"]))
        self._prepared_ordinal = ordinal

    def _check_prepared_start(self, phase, request_id, body):
        prepared = self._prepared_requests.get(request_id)
        if prepared is None:
            raise EvidenceError("request_snapshot_missing")
        if prepared[0] != phase:
            raise EvidenceError("request_body_identity_mismatch")
        messages_hash = body.get("messages_sha256")
        if messages_hash is None and "messages" in body:
            messages_hash = digest(self.redactor.clean(body["messages"]))
        if prepared[2] != messages_hash:
            raise EvidenceError("request_messages_hash_mismatch")


def frozen_inputs(run_id, documents, configuration_source, redactor, *, encoded_documents=None):
    """Atomic inputs envelope construction from frozen documents and real source bytes."""
    source = {"media_type": None, "data": None, "missing_reason": "not_persisted"} if configuration_source is None else configuration_source
    try:
        if type(source) is not dict or set(source) != {"media_type", "data", "missing_reason"}:
            raise ValueError
        raw, encoded = source["data"], None
        if raw is not None:
            if type(raw) is not bytes or source["missing_reason"] is not None:
                raise ValueError
            raw = redactor.text(raw.decode("utf-8")).encode("utf-8")
            encoded = {
                "media_type": source["media_type"], "encoding": "base64",
                "content": base64.b64encode(raw).decode("ascii"),
                "sha256": sha256_bytes(raw), "bytes": len(raw),
            }
        elif source["media_type"] is not None:
            raise ValueError
        pre = encoded_documents or {}
        envelope = {
            "schema_version": SCHEMA_VERSION, "evidence_layout_version": 2, "run_id": run_id,
            "documents": {
                n: {"payload": p, "sha256": sha256_bytes(pre[n] if n in pre else json_bytes(p))}
                for n, p in documents.items()
            },
            "configuration_source": encoded, "configuration_source_missing_reason": source["missing_reason"],
        }
        validate_document("inputs", envelope)
    except (ValueError, UnicodeError, ContractError) as exc:
        raise EvidenceError("invalid_inputs_container") from exc
    return envelope


def trial_for(plan, trial_id):
    validate_document("plan", plan)
    for trial in plan["trials"]:
        if trial["trial_id"] == trial_id:
            return trial
    raise EvidenceError("trial_not_in_plan")


def trial_inputs(plan, trial_id, config, bundle, *, resume_case_ids=(), parent=None, rerun_parent=None):
    if rerun_parent and (parent or resume_case_ids):
        raise EvidenceError("rerun_parent_conflicts_with_trial_parent")
    trial = trial_for(plan, trial_id)
    validate_document("config", config)
    validate_document("bundle", bundle)
    workload = next(w for w in plan["experiment"]["workloads"] if w["workload_id"] == trial["workload_id"])
    if workload["protocol"]["kind"] == "duration" and resume_case_ids:
        raise EvidenceError("duration_resume_requires_new_window")
    return trial, workload


class TrialJournal(RunRecords, EvidenceStore):
    def __init__(
        self, root, plan, trial_id, config, bundle, *, redactor=None, parent=None,
        resume_case_ids=(), diagnostic=False, run_id=None, kind="run", execution_mode="experiment",
        rerun_parent=None, scoring_context, source_identity=None, configuration_source=None,
        pre_encoded_config: bytes | None = None, pre_encoded_bundle: bytes | None = None,
    ):
        source_identity = source_identity or tool_source_hash()
        trial, workload = trial_inputs(plan, trial_id, config, bundle, resume_case_ids=resume_case_ids, parent=parent, rerun_parent=rerun_parent)
        self.duration_protocol = workload["protocol"] if workload["protocol"]["kind"] == "duration" else None
        self.strict_output = workload.get("output_mode") == "strict_fixed_length"
        self.cache_protocol = workload.get("cache_protocol")
        selected = list(resume_case_ids) if resume_case_ids else list(trial["case_order"])
        for bad, reason in (
            (not selected or len(set(selected)) != len(selected), "invalid_trial_selection"),
            (selected != [cid for cid in trial["case_order"] if cid in set(selected)], "selection_changes_frozen_order"),
            (not set(selected).issubset(c["case_id"] for c in bundle["cases"]), "selection_case_absent"),
            (bool(resume_case_ids) and not parent, "resume_requires_parent_evidence"),
            (bool(parent) and parent["run"]["plan_sha256"] != plan["plan_sha256"], "parent_plan_mismatch"),
        ):
            if bad:
                raise EvidenceError(reason)
        if resume_case_ids:
            if parent["run"]["trial_id"] != trial_id:
                raise EvidenceError("resume_trial_mismatch")
            if selected != [r["case_id"] for r in parent["requests"] if r["execution_state"] == "not_executed"]:
                raise EvidenceError("resume_must_select_all_and_only_unexecuted")
        elif parent:
            prev = trial_for(plan, parent["run"]["trial_id"])
            if prev["workload_id"] != trial["workload_id"] or prev["repeat_index"] + 1 != trial["repeat_index"]:
                raise EvidenceError("repeat_parent_mismatch")
        if redactor and (redactor.contains_secret(config) or redactor.contains_secret(bundle)):
            raise EvidenceError("sensitive_frozen_input")
        self.scoring_context, self.experiment_id, self.trial_id = scoring_context, plan["experiment"]["experiment_id"], trial_id
        self._initialize(root, redactor, run_id=run_id)
        self._initialize_records(config)
        ancestor = parent or rerun_parent
        self.kind, self.execution_mode = kind, execution_mode
        run = {
            "kind": kind, "execution_mode": execution_mode, "origin": "measured", "schema_version": SCHEMA_VERSION,
            "run_id": self.run_id, "experiment_id": self.experiment_id, "trial_id": trial_id,
            "plan_sha256": plan["plan_sha256"], "parent_run_id": ancestor["run"]["run_id"] if ancestor else None,
            "relation": "rerun" if rerun_parent else "resume" if resume_case_ids else "repeat" if parent else "initial",
            "tool_version": __version__, "tool_source_sha256": source_identity,
            "definition_versions": plan["experiment"]["definition_versions"],
            "resumed_case_ids": list(resume_case_ids), "diagnostic": diagnostic,
        }
        config_bytes = json_bytes(config) if pre_encoded_config is None else pre_encoded_config
        bundle_bytes = json_bytes(bundle) if pre_encoded_bundle is None else pre_encoded_bundle
        selection = {
            "schema_version": SCHEMA_VERSION, "run_id": self.run_id, "trial_id": trial_id, "case_ids": selected,
            "scorer_sha256": self.scoring_context.identity(),
            "config_sha256": sha256_bytes(config_bytes),
            "bundle_sha256": sha256_bytes(bundle_bytes),
            "parent_events_sha256": ancestor["events_sha256"] if ancestor else None,
        }
        try:
            validate_document("run", run)
            validate_document("selection", selection)
            inputs = frozen_inputs(
                self.run_id,
                {"run": run, "plan": plan, "selection": selection, "config": config, "bundle": bundle},
                configuration_source, self.redactor, encoded_documents={"config": config_bytes, "bundle": bundle_bytes},
            )
            atomic_bytes(self.path / "inputs.json", json_bytes(inputs))
            self._open_logs(_LAYOUT2_LOGS)
        except BaseException:
            for s in self._logs.values():
                s.close()
            raise
        self.selected, self.scorer_sha256 = selected, selection["scorer_sha256"]
        emit_live_event({"kind": "run_created", "run_id": self.run_id, "run_path": str(self.path.resolve())})

    def _publish_observation(self, row):
        self._append_encoded("observations.jsonl", json_bytes(row), sync=False)
        self._logs["observations.jsonl"].flush()

    def _publish_prepared(self, row):
        self._append_encoded("request-bodies.jsonl", json_bytes(row), sync=True)

    def snapshot(self, name, value):
        if name != "manifest.json":
            raise EvidenceError("invalid_observation_record")
        try:
            super().snapshot(name, value)
        except EvidenceError as exc:
            self._write_error = exc
            raise

    def text_snapshot(self, name, value):
        raise EvidenceError("invalid_observation_record")

    def event(self, event_type, phase, request_id, data, *, monotonic_ns=None):
        self._ensure_writable()
        if event_type == "request_started":
            self._check_prepared_start(phase, request_id, data["body"])
        seq = self._seq["events.jsonl"] + 1
        event = {
            "schema_version": SCHEMA_VERSION, "run_id": self.run_id,
            "experiment_id": self.experiment_id, "trial_id": self.trial_id,
            "seq": seq, "phase": phase, "request_id": request_id,
            "monotonic_ns": time.monotonic_ns() if monotonic_ns is None else monotonic_ns,
            "clock_id": self.clock_id, "utc": now_iso(),
            "event_type": event_type, "data": data,
        }
        validate_document("event", event)
        self._append("events.jsonl", event, sync=event_type in ("request_started", "request_finished", "score", "run_stopped"))
        self._seq["events.jsonl"] = seq
        emit_live_event({"kind": "trial_event", "run_id": self.run_id, "row": event})
        return event

    def sample(self, sample):
        value = self.append_sample(sample, experiment_id=self.experiment_id, trial_id=self.trial_id)
        emit_live_event({"kind": "memory_sample", "run_id": self.run_id, "row": value})

    def seal(self, extra=None):
        try:
            super().seal({
                **(extra or {}),
                "experiment_id": self.experiment_id, "trial_id": self.trial_id,
                "kind": self.kind, "execution_mode": self.execution_mode,
                "origin": "measured", "evidence_layout_version": 2,
            })
        except BaseException as exc:
            if not self.sealed:
                self._write_error = exc if isinstance(exc, EvidenceError) else EvidenceError("evidence_flush_failed")
            raise
