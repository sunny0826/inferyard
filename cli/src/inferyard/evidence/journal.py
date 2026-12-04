"""Append-only trial evidence; never reopen or mutate a prior run."""

import hashlib
import time
from datetime import UTC, datetime

from inferyard import SCHEMA_VERSION, __version__
from inferyard.contracts.validation import validate_document, json_bytes
from inferyard.errors import EvidenceError
from inferyard.evidence.run_inputs import frozen_inputs
from inferyard.evidence.run_records import RunRecords
from inferyard.evidence.storage import EvidenceStore, atomic_bytes
from inferyard.provenance import tool_source_hash
from inferyard.runtime.live_events import emit_live_event


def trial_for(plan, trial_id):
    validate_document("plan", plan)
    for trial in plan["trials"]:
        if trial["trial_id"] == trial_id:
            return trial
    raise EvidenceError("trial_not_in_plan")


def trial_inputs(
    plan,
    trial_id,
    config,
    bundle,
    *,
    resume_case_ids=(),
    parent=None,
    rerun_parent=None,
):
    """Frozen scope checks; config-dependent workload rules stay with the caller."""
    if rerun_parent and (parent or resume_case_ids):
        raise EvidenceError("rerun_parent_conflicts_with_trial_parent")
    trial = trial_for(plan, trial_id)
    validate_document("config", config)
    validate_document("bundle", bundle)
    workload = next(
        w for w in plan["experiment"]["workloads"] if w["workload_id"] == trial["workload_id"]
    )
    if workload["protocol"]["kind"] == "duration" and resume_case_ids:
        raise EvidenceError("duration_resume_requires_new_window")
    return trial, workload


class TrialJournal(RunRecords, EvidenceStore):
    def observation(self, name, value):
        if name in ("external-cpu.jsonl", "request-environment.jsonl", "safety-checks.jsonl"):
            self._ensure_writable()
            if name not in self._logs:
                self._open_logs((name,))
            self._append(name, value)
        else:
            super().observation(name, value)

    def __init__(
        self,
        root,
        plan,
        trial_id,
        config,
        bundle,
        *,
        redactor=None,
        parent=None,
        resume_case_ids=(),
        diagnostic=False,
        run_id=None,
        kind="run",
        execution_mode="experiment",
        rerun_parent=None,
        scoring_context,
        source_identity=None,
        configuration_source=None,
        pre_encoded_config: bytes | None = None,
        pre_encoded_bundle: bytes | None = None,
    ):
        source_identity = source_identity or tool_source_hash()
        trial, workload = trial_inputs(
            plan,
            trial_id,
            config,
            bundle,
            resume_case_ids=resume_case_ids,
            parent=parent,
            rerun_parent=rerun_parent,
        )
        self.duration_protocol = (
            workload["protocol"] if workload["protocol"]["kind"] == "duration" else None
        )
        self.strict_output = workload.get("output_mode") == "strict_fixed_length"
        self.cache_protocol = workload.get("cache_protocol")
        selected = list(resume_case_ids) if resume_case_ids else list(trial["case_order"])
        if not selected or len(set(selected)) != len(selected):
            raise EvidenceError("invalid_trial_selection")
        if selected != [cid for cid in trial["case_order"] if cid in set(selected)]:
            raise EvidenceError("selection_changes_frozen_order")
        if not set(selected).issubset(c["case_id"] for c in bundle["cases"]):
            raise EvidenceError("selection_case_absent")
        if resume_case_ids and not parent:
            raise EvidenceError("resume_requires_parent_evidence")
        if parent and parent["run"]["plan_sha256"] != plan["plan_sha256"]:
            raise EvidenceError("parent_plan_mismatch")
        if resume_case_ids:
            if parent["run"]["trial_id"] != trial_id:
                raise EvidenceError("resume_trial_mismatch")
            available = [
                r["case_id"] for r in parent["requests"] if r["execution_state"] == "not_executed"
            ]
            if selected != available:
                raise EvidenceError("resume_must_select_all_and_only_unexecuted")
        elif parent:
            previous = trial_for(plan, parent["run"]["trial_id"])
            if (
                previous["workload_id"] != trial["workload_id"]
                or previous["repeat_index"] + 1 != trial["repeat_index"]
            ):
                raise EvidenceError("repeat_parent_mismatch")
        if redactor and (redactor.contains_secret(config) or redactor.contains_secret(bundle)):
            raise EvidenceError("sensitive_frozen_input")
        self.scoring_context = scoring_context
        self.experiment_id = plan["experiment"]["experiment_id"]
        self.trial_id = trial_id
        self._initialize(root, redactor, run_id=run_id)
        self._initialize_records(config)
        ancestor = parent or rerun_parent
        self.kind, self.execution_mode = kind, execution_mode
        run = dict(
            kind=kind,
            execution_mode=execution_mode,
            origin="measured",
            schema_version=SCHEMA_VERSION,
            run_id=self.run_id,
            experiment_id=self.experiment_id,
            trial_id=trial_id,
            plan_sha256=plan["plan_sha256"],
            parent_run_id=ancestor["run"]["run_id"] if ancestor else None,
            relation="rerun"
            if rerun_parent
            else "resume"
            if resume_case_ids
            else "repeat"
            if parent
            else "initial",
            tool_version=__version__,
            tool_source_sha256=source_identity,
            definition_versions=plan["experiment"]["definition_versions"],
            resumed_case_ids=list(resume_case_ids),
            diagnostic=diagnostic,
        )
        config_bytes = pre_encoded_config if pre_encoded_config is not None else json_bytes(config)
        bundle_bytes = pre_encoded_bundle if pre_encoded_bundle is not None else json_bytes(bundle)
        selection = dict(
            schema_version=SCHEMA_VERSION,
            run_id=self.run_id,
            trial_id=trial_id,
            case_ids=selected,
            scorer_sha256=self.scoring_context.identity(),
            config_sha256=hashlib.sha256(config_bytes).hexdigest(),
            bundle_sha256=hashlib.sha256(bundle_bytes).hexdigest(),
            parent_events_sha256=ancestor["events_sha256"] if ancestor else None,
        )
        try:
            validate_document("run", run)
            validate_document("selection", selection)
            inputs = frozen_inputs(
                self.run_id,
                {
                    "run": run,
                    "plan": plan,
                    "selection": selection,
                    "config": config,
                    "bundle": bundle,
                },
                configuration_source,
                self.redactor,
                encoded_documents={"config": config_bytes, "bundle": bundle_bytes},
            )
            atomic_bytes(self.path / "inputs.json", json_bytes(inputs))
            self._open_logs(
                (
                    "observations.jsonl",
                    "request-bodies.jsonl",
                    "events.jsonl",
                    "memory.jsonl",
                    "environment.jsonl",
                    "schedule.jsonl",
                )
            )
        except BaseException:
            for stream in self._logs.values():
                stream.close()
            raise
        self.selected = selected
        self.scorer_sha256 = selection["scorer_sha256"]
        emit_live_event(
            {
                "kind": "run_created",
                "run_id": self.run_id,
                "run_path": str(self.path.resolve()),
            }
        )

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
        event = dict(
            schema_version=SCHEMA_VERSION,
            run_id=self.run_id,
            experiment_id=self.experiment_id,
            trial_id=self.trial_id,
            seq=seq,
            phase=phase,
            request_id=request_id,
            monotonic_ns=time.monotonic_ns() if monotonic_ns is None else monotonic_ns,
            clock_id=self.clock_id,
            utc=datetime.now(UTC).isoformat(),
            event_type=event_type,
            data=data,
        )
        validate_document("event", event)
        self._append(
            "events.jsonl",
            event,
            sync=event_type in ("request_started", "request_finished", "score", "run_stopped"),
        )
        self._seq["events.jsonl"] = seq
        emit_live_event({"kind": "trial_event", "run_id": self.run_id, "row": event})
        return event

    def sample(self, sample):
        seq = self._seq["memory.jsonl"] + 1
        value = {
            **sample,
            "schema_version": SCHEMA_VERSION,
            "run_id": self.run_id,
            "experiment_id": self.experiment_id,
            "trial_id": self.trial_id,
            "seq": seq,
            "clock_id": self.clock_id,
            "utc": datetime.now(UTC).isoformat(),
        }
        validate_document("sample", value)
        self._append("memory.jsonl", value)
        self._seq["memory.jsonl"] = seq
        emit_live_event({"kind": "memory_sample", "run_id": self.run_id, "row": value})

    def seal(self, extra=None):
        try:
            super().seal(
                {
                    **(extra or {}),
                    "experiment_id": self.experiment_id,
                    "trial_id": self.trial_id,
                    "kind": self.kind,
                    "execution_mode": self.execution_mode,
                    "origin": "measured",
                    "evidence_layout_version": 2,
                }
            )
        except BaseException as exc:
            if not self.sealed:
                self._write_error = (
                    exc
                    if isinstance(exc, EvidenceError)
                    else EvidenceError("evidence_flush_failed")
                )
            raise
