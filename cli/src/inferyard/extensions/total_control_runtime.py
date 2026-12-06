"""ABBA total-control drivers: v1 observer runtime, v2 trial-runner control, and baseline journal."""

import asyncio
import time
import uuid
from copy import deepcopy
from dataclasses import replace
from pathlib import Path

from inferyard.analysis.scoring import ScoringContext
from inferyard.contracts.json_digest import digest
from inferyard.contracts.validation import validate_document
from inferyard.errors import EvidenceError
from inferyard.evidence.journal import trial_for
from inferyard.evidence.run_records import RunRecords
from inferyard.evidence.storage import read_json, sha256_file
from inferyard.extensions.extension_evidence import ExtensionJournal
from inferyard.extensions.total_observer_control import run_total
from inferyard.platforms.external_cpu import read_boot_id
from inferyard.platforms.identity import environment_snapshot
from inferyard.platforms.resources import ResourceSampler
from inferyard.runtime.overhead_runner import ResourceOffSampler, request_projection
from inferyard.runtime.safety import SafetyGuard
from inferyard.runtime.safety_trace import SafetyTrace
from inferyard.runtime.trial_runner import TrialDependencies, run_trial


def formal_requests_from_events(events):
    starts = {e["request_id"]: e["data"] for e in events if e["phase"] == "formal" and e["event_type"] == "request_started"}
    return [{**e["data"], "case_id": starts[e["request_id"]]["case_id"]} for e in events if e["phase"] == "formal" and e["event_type"] == "request_finished"]


def projected_arm_requests(rows):
    return [
        {"case_id": r["case_id"], "state": r["execution_state"], "duration_ns": r["duration_ns"], "output_sha256": r["output_identity"]}
        for r in (request_projection(row) for row in rows)
    ]


class BaselineJournal(RunRecords):
    """In-memory response preservation for a frozen, guarded observation-off trial."""

    def __init__(self, root, plan, trial_id, config, bundle, *, redactor, **kwargs):
        trial = trial_for(plan, trial_id)
        self.path, self.run_id = root, "baseline-" + uuid.uuid4().hex
        self.kind, self.clock_id = "run", read_boot_id() + ":CLOCK_MONOTONIC"
        self.selected = trial["case_order"]
        self.scoring_context = kwargs.get("scoring_context") or ScoringContext()
        self.scorer_sha256, self.redactor = self.scoring_context.identity(), redactor
        self.duration_protocol = self.cache_protocol = None
        self.strict_output = self.sealed = False
        self.bundle, self.config, self.trial_id = bundle, config, trial_id
        self.events, self.snapshots, self.observations = [], {}, []
        self._initialize_records(config)
        for name, val in (("plan.json", plan), ("config.frozen.json", config), ("bundle.json", bundle)):
            self.snapshot(name, val)

    def _ensure_writable(self):
        if self.sealed:
            raise EvidenceError("sealed_run")

    def _publish_observation(self, row):
        from inferyard.evidence.native import clean_receipt_name
        from inferyard.evidence.trial_reads import OBSERVATION_FILES

        kind, stage, key = row["kind"], row["stage"], row["key"]
        name = (
            clean_receipt_name(key) if kind == "native_clean_receipt"
            else OBSERVATION_FILES[(kind, None if kind in ("identity", "service_properties") else stage)]
        )
        self.snapshot(name, row["payload"])

    def _publish_prepared(self, row):
        from inferyard.evidence.request_snapshots import snapshot_filename

        self.snapshot(snapshot_filename(self.run_id, row["phase"], row["ordinal"]), row["body"])

    def snapshot(self, name, data):
        self.snapshots[name] = deepcopy(self.redactor.clean(data))

    def event(self, kind, phase, request_id, data, *, monotonic_ns=None):
        self.events.append({
            "event_type": kind, "phase": phase, "request_id": request_id,
            "data": deepcopy(self.redactor.clean(data)), "monotonic_ns": monotonic_ns,
        })

    def observation(self, name, data):
        self.observations.append({"path": name, "data": deepcopy(self.redactor.clean(data))})

    def seal(self):
        self.sealed = True

    def close(self):
        pass

    def data(self):
        return {"requests": formal_requests_from_events(self.events)}

    def buffer(self):
        return {
            "definition": "trial_control_baseline.v1",
            "run_id": self.run_id,
            "clock_id": self.clock_id,
            "snapshots": self.snapshots,
            "events": self.events,
            "observations": self.observations,
            "requests": self.data()["requests"],
            "preservation": "memory_during_arm_file_after_measured_close",
        }


class CommonGuardSafety:
    """Independent common guard substitutes for in-process observation in off arms."""

    def __init__(self, policy, config, environment):
        self.policy, self.last = policy, None

    def check(self, *, periodic=False):
        pass

    def metadata(self):
        return {"policy": self.policy, "scope": "separately_bound_common_independent_guard"}


class Observer:
    def __init__(self, mode, root, config, bundle, policy):
        self.mode, self.root, self.config, self.bundle, self.policy = mode, root, config, bundle, policy
        self.store = self.sampler = self.task = self.safety_task = None

    async def open(self):
        if self.mode == "off":
            return
        self.store = ExtensionJournal(self.root)
        start = environment_snapshot()
        for name, val in (("config.frozen.json", self.config), ("bundle.json", self.bundle), ("environment.start.json", start)):
            self.store.snapshot(name, val)
        self.sampler = ResourceSampler(self.store, self.config)
        self.sampler.use_start_environment(start)
        self.safety = SafetyGuard(self.policy, self.config, environment_snapshot)
        self.trace = SafetyTrace(self.store, self.policy["interval_seconds"])
        self.trace.check(self.safety.check, self.safety)
        self.task = asyncio.create_task(self.sampler.run())
        self.safety_task = asyncio.create_task(self.safety_loop())

    async def safety_loop(self):
        while not self.sampler.stopped:
            await asyncio.sleep(self.policy["interval_seconds"])
            self.trace.check(lambda: self.safety.check(periodic=True), self.safety, periodic=True)

    def emit(self, kind, data):
        if self.store:
            self.store.event(kind, "formal", data.get("request_id"), data)

    def before(self, row):
        if not self.store:
            return
        for task in (self.task, self.safety_task):
            if task.done():
                task.result()
        self.trace.check(self.safety.check, self.safety)
        self.sampler.set_phase("formal", row["request_id"])
        self.sampler.before_request()
        self.sampler.boundary("request_start")
        self.emit("request_started", row)

    def after(self, row):
        if self.store:
            self.sampler.boundary("request_end")
            self.trace.check(self.safety.check, self.safety)
            self.emit("request_finished", row)

    async def close(self):
        if not self.store:
            return
        try:
            if self.sampler:
                self.sampler.stopped = True
            tasks = [t for t in (self.task, self.safety_task) if t]
            for t in tasks:
                if not t.done():
                    t.cancel()
            for res in await asyncio.gather(*tasks, return_exceptions=True):
                if isinstance(res, Exception) and not isinstance(res, asyncio.CancelledError):
                    raise res
            self.store.snapshot("environment.end.json", environment_snapshot())
            self.store.flush(sync=True)
            self.store.seal()
        finally:
            self.store.close()


async def execute_total(spec, adapter, root, config, bundle, guard, sink):
    async def workload(observer):
        adapter.record = observer.emit
        first, idle_wait = spec["case_ids"][0], config["execution"]["idle_wait_seconds"]
        for _ in range(config["execution"]["warmup_count"]):
            if guard.stopped():
                raise RuntimeError("independent_guard_stopped")
            await adapter.infer(first, 0)
            if not await adapter.wait_idle(0, idle_wait):
                raise RuntimeError("total_control_warmup_not_drained")
        rows = []
        for i, case in enumerate(spec["case_ids"]):
            if guard.stopped():
                break
            row, started = {"case_id": case, "request_id": f"control-{i}"}, time.monotonic_ns()
            observer.before(row)
            res = await adapter.infer(case, 0)
            if not await adapter.wait_idle(0, idle_wait):
                raise RuntimeError("total_control_slot_not_drained")
            row.update(state=res["state"], output_sha256=digest({k: res.get(k) for k in ("answer", "usage", "state")}))
            observer.after(row)
            row["duration_ns"] = time.monotonic_ns() - started
            rows.append(row)
        return rows

    return await run_total(spec, workload, lambda mode: Observer(mode, root / "observer-arms", config, bundle, guard.policy), guard, arm_sink=sink)


def read_trial_plan(spec, config, bundle, digest_fn):
    plan = read_json(Path(spec["trial_plan_path"]))
    validate_document("plan", plan)
    if plan["plan_sha256"] != spec["trial_plan_sha256"]:
        raise EvidenceError("total_control_trial_plan_hash_mismatch")
    trial = trial_for(plan, spec["trial_id"])
    w = next(w for w in plan["experiment"]["workloads"] if w["workload_id"] == trial["workload_id"])
    if (
        w["protocol"]["kind"] != "fixed" or w.get("output_mode") or w.get("cache_protocol")
        or trial["case_order"] != spec["case_ids"]
        or w["config"]["sha256"] != digest_fn(config) or w["bundle"]["sha256"] != digest_fn(bundle)
    ):
        raise EvidenceError("total_control_trial_inputs_mismatch")
    return plan


async def execute_complete(spec, plan, loaded, parent_store, lock, guard, *, dependencies=None, source_identity=None):
    from inferyard.provenance import tool_source_hash

    source_identity = source_identity or tool_source_hash()
    scoring_context, deps, pending = ScoringContext(), dependencies or TrialDependencies(), []

    class Arm:
        def __init__(self, mode):
            self.mode, self.baseline, self.trial_path, self.index = mode, None, None, len(pending) + 1
            pending.append(self)

        async def open(self):
            pass

        async def close(self):
            pass

        def deferred_evidence(self):
            ident = {"measurement_path": "run_trial.v1", "trial_plan_sha256": plan["plan_sha256"]}
            if self.mode == "off" and self.baseline is not None:
                filename = f"baseline-{self.index}.json"
                parent_store.snapshot(filename, self.baseline.buffer())
                ident["baseline_path"] = filename
            elif self.trial_path is not None:
                ident["trial_path"] = str(self.trial_path.relative_to(parent_store.path))
                ident["trial_manifest_sha256"] = sha256_file(self.trial_path / "manifest.json")
            return ident

    async def workload(arm):
        if guard.stopped():
            raise EvidenceError("total_control_common_guard_stopped")

        def journal(*args, **kwargs):
            arm.baseline = BaselineJournal(parent_store.path, *args[1:], **kwargs)
            return arm.baseline

        local = deps if arm.mode == "on" else replace(
            deps, journal=journal, readout=lambda store: store.data(), sampler=ResourceOffSampler, safety=CommonGuardSafety
        )
        code, data, path = await run_trial(
            plan, spec["trial_id"], loaded, parent_store.path / "observer-arms",
            dependencies=local, host_lock=lock, wall_budget_seconds=spec["max_wall_seconds"],
            source_identity=source_identity, scoring_context=scoring_context,
        )
        if arm.mode == "on":
            arm.trial_path = path
        if code != 0 or guard.stopped():
            raise EvidenceError("total_control_formal_trial_incomplete")
        rows = projected_arm_requests(data["requests"])
        if any(r["state"] != "completed" or r["output_sha256"] is None for r in rows):
            raise EvidenceError("total_control_formal_output_incomplete")
        return rows

    return await run_total(
        spec, workload, Arm, guard,
        arm_sink=lambda arms: parent_store.event("control_checkpoint", "formal", None, {"arms": arms}),
    )
