"""A complete fixed-trial lifecycle on a manually prepared local service."""

from __future__ import annotations

import asyncio
import os
import shutil
import time
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Protocol

from inferyard.analysis.input_lengths import bind_token_counts, check_input_target
from inferyard.analysis.ledger import read_trial
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.config.bundle import require_review
from inferyard.config.plan_inputs import validate_workload_inputs
from inferyard.contracts.engine_profiles import is_local
from inferyard.contracts.error_reasons import safe_reason
from inferyard.contracts.redaction import Redactor
from inferyard.errors import ContractError, EvidenceError, PreflightError, UnsupportedFormat
from inferyard.evidence.journal import TrialJournal, trial_for, trial_inputs
from inferyard.evidence.storage import read_json
from inferyard.evidence.token_budgets import collect_budgets
from inferyard.platforms.identity import memory_available, process_start_ticks, static_preflight
from inferyard.platforms.resources import ResourceSampler
from inferyard.registry import WINDOWS_BATCH_ADAPTERS, adapter_factory
from inferyard.runtime.request_execution import TrialRequests
from inferyard.runtime.runner import (
    Dependencies, _guard as _default_guard, read_configuration_source, resolve_secret,
    transport_config,
)
from inferyard.runtime.safety import SafetyGuard, SafetyTrace, monitor
from inferyard.runtime.service_observation import observation_manifest
from inferyard.runtime.signals import install_termination_handler
from inferyard.runtime.trial_finalization import finish_trial
from inferyard.runtime.trial_lifecycle import (
    InitialIdle, SingleProfile, TrialDeadline, prepare_service, probe_service, run_formal,
    warmup_and_baseline,
)

_INTERNAL_TRIAL_ERRORS = (
    RuntimeError, ValueError, TypeError, LookupError, ArithmeticError, AttributeError,
    AssertionError, ImportError, MemoryError,
)


if TYPE_CHECKING:
    from collections.abc import Callable, Sequence
    from typing import TypedDict, Unpack

    from inferyard.config.loader import LoadedConfig
    from inferyard.contracts.json_digest import JSONRecord, JSONValue
    from inferyard.platforms.identity import FileIdentity
    from inferyard.runtime.lock import HostLock
    from inferyard.runtime.runner import EnvironmentFn, SamplerFactory, ScorerFn
    from inferyard.runtime.safety import _SafetyReadings

    class SafetyFactory(Protocol):
        def __call__(self, policy: JSONRecord, config: JSONRecord, environment: EnvironmentFn) -> SafetyGuard: ...

    class _TrialKwargs(TypedDict, total=False):
        parent: JSONRecord | None
        resume_case_ids: Sequence[str]
        diagnostic: bool
        recovery_confirm: str | None
        recovery_note: str | None
        dependencies: Dependencies | None
        host_lock: HostLock | None
        service_binding: JSONRecord | None
        wall_budget_seconds: float | None
        scoring_context: ScoringContext | None
        source_identity: str | None
        profile: SingleProfile | None

    type _TrialResult = tuple[int, dict[str, JSONValue | Path], Path]


@dataclass
class TrialDependencies(Dependencies):
    scorer: ScorerFn = score_case
    sampler: SamplerFactory = ResourceSampler
    safety: SafetyFactory = SafetyGuard
    journal: type[TrialJournal] = TrialJournal
    readout: Callable[[TrialJournal], JSONRecord] | None = None


@dataclass(frozen=True)
class _TrialOptions:
    parent: JSONRecord | None = None
    resume_case_ids: Sequence[str] = ()
    diagnostic: bool = False
    recovery_confirm: str | None = None
    recovery_note: str | None = None
    dependencies: Dependencies | None = None
    host_lock: HostLock | None = None
    service_binding: JSONRecord | None = None
    wall_budget_seconds: float | None = None
    scoring_context: ScoringContext | None = None
    source_identity: str | None = None
    profile: SingleProfile | None = None


def _open_batch_store(
    plan: JSONRecord, trial_id: str, loaded: LoadedConfig, output_root: Path, deps: Dependencies, opts: _TrialOptions,
) -> tuple[TrialJournal, float, float, str | None, JSONRecord]:
    config, bundle = loaded.config.to_dict(), loaded.bundle.to_dict()
    trial = trial_for(plan, trial_id)
    allowed_seconds = min(trial["total_budget_seconds"], opts.wall_budget_seconds) if opts.wall_budget_seconds is not None else trial["total_budget_seconds"]
    if allowed_seconds <= 0:
        raise PreflightError("experiment_wall_budget_exhausted")
    started_at, secret = time.monotonic(), resolve_secret(config)
    configuration_source = read_configuration_source(loaded)
    _, workload = trial_inputs(plan, trial_id, config, bundle, resume_case_ids=opts.resume_case_ids, parent=opts.parent)
    validate_workload_inputs(workload, config, bundle, experiment_profile=plan["experiment"].get("profile"))
    journal_cls = getattr(deps, "journal", TrialJournal)
    journal_extra = {"pre_encoded_config": loaded.config.to_bytes(), "pre_encoded_bundle": loaded.bundle.to_bytes()} if journal_cls is TrialJournal else {}
    store = journal_cls(
        output_root, plan, trial_id, config, bundle,
        redactor=Redactor([secret] if secret else []), parent=opts.parent,
        resume_case_ids=opts.resume_case_ids, diagnostic=opts.diagnostic,
        scoring_context=opts.scoring_context or ScoringContext(),
        source_identity=opts.source_identity, configuration_source=configuration_source, **journal_extra,
    )
    return store, started_at, allowed_seconds, secret, trial


class _TrialRun:
    def __init__(
        self, plan: JSONRecord, trial_id: str, loaded: LoadedConfig, output_root: Path, opts: _TrialOptions,
    ) -> None:
        self.plan, self.trial_id, self.loaded, self.opts = plan, trial_id, loaded, opts
        self.profile = opts.profile
        self.single = opts.profile is not None
        self.config, self.bundle = loaded.config.to_dict(), loaded.bundle.to_dict()
        if not self.single and os.name == "nt" and opts.dependencies is None and self.config["engine"]["adapter"] not in WINDOWS_BATCH_ADAPTERS:
            raise PreflightError("windows_phase2_live_not_supported")
        self.deps = opts.dependencies or TrialDependencies(adapter=adapter_factory(self.config["engine"]["adapter"]))
        if self.single:
            assert self.profile is not None
            self.store, self.trial = self.profile.store, None
            self.started_at, self.allowed_seconds, self.secret = self.profile.started_at, self.profile.allowed_seconds, self.profile.secret
        else:
            self.store, self.started_at, self.allowed_seconds, self.secret, self.trial = _open_batch_store(
                plan, trial_id, loaded, output_root, self.deps, opts,
            )
        self.lock, self.locked = opts.host_lock or self.deps.lock(), False
        self.adapter = self.sampler = self.sampler_task = self.execution = None
        self.safety = self.safety_task = self.safety_stop_event = self.safety_reason = self.safety_trace = None
        self.identity, self.files, self.reason, self.code, self.finalizing = {}, (), "plan_finished", 0, False
        self.preflight_local_bound = self.preflight_prism_bound = False
        self.deadline = TrialDeadline(self.started_at, self.allowed_seconds, profile=self.profile)
        self.idle_state = InitialIdle() if self.single else None

    def _check_budget_and_files(self, cfg: JSONRecord, fls: Sequence[FileIdentity], *, periodic: bool, service: bool) -> None:
        budget = self.plan["experiment"]["budget"]
        if shutil.disk_usage(self.store.path).free < budget["min_disk_bytes"]:
            raise PreflightError("disk_safety_budget_reached")
        if memory_available() < budget["min_available_memory_bytes"]:
            raise PreflightError("memory_safety_budget_reached")
        if not (is_local(cfg) and periodic):
            if service:
                self.deps.guard(cfg, fls)
            elif not all(item.unchanged() for item in fls):
                raise PreflightError("identity_file_changed")

    def _check_guard(
        self, cfg: JSONRecord, fls: Sequence[FileIdentity], *, periodic: bool = False, service: bool = True, thermal: bool = False,
    ) -> None:
        cfg = transport_config(cfg, self.adapter)
        if self.single:
            self.deadline.check()
            if not is_local(cfg):
                if service:
                    self.deps.guard(cfg, fls)
                elif not all(item.unchanged() for item in fls):
                    raise PreflightError("identity_file_changed")
                self.deadline.check()
                return
        self._check_budget_and_files(cfg, fls, periodic=periodic, service=service)
        if self.safety is not None:
            if thermal and isinstance(self.safety, SafetyGuard):
                self.safety.check(periodic=periodic, include_thermal=True)
            else:
                self.safety.check(periodic=periodic)

    def _guard(
        self, cfg: JSONRecord, fls: Sequence[FileIdentity], *, periodic: bool = False, service: bool = True, thermal: bool = False,
    ) -> None:
        if self.safety_trace is None:
            return self._check_guard(cfg, fls, periodic=periodic, service=service, thermal=thermal)
        return self.safety_trace.check(
            lambda: self._check_guard(cfg, fls, periodic=periodic, service=service, thermal=thermal),
            self.safety, periodic=periodic,
        )

    def _confirm_incarnation(self, include_workers: bool, err: str) -> None:
        proc_info = self.identity["process"]
        rows = (proc_info, *proc_info.get("workers", ())) if include_workers else (proc_info,)
        if any(process_start_ticks(r["pid"]) != r["start_ticks"] for r in rows):
            raise PreflightError(err)

    def _guard_bound(self) -> None:
        if self.preflight_local_bound:
            self._confirm_incarnation(True, "local_engine_bound_service_changed")
            self._guard(self.config, self.files, service=False)
        elif self.preflight_prism_bound:
            self._confirm_incarnation(False, "service_process_identity_changed")
            self._guard(self.config, self.files, service=False)
        else:
            self._guard(self.config, self.files)

    def _request_guard(self, cfg: JSONRecord, fls: Sequence[FileIdentity], *, service: bool = True) -> None:
        if self.preflight_prism_bound and service:
            self._confirm_incarnation(False, "service_process_identity_changed")
            return self._guard(cfg, fls, service=False)
        return self._guard(cfg, fls, service=service)

    def _safety_stop(self, value: str) -> None:
        self.safety_reason = value
        if self.execution is not None:
            self.execution.cancellation_reason = value
        if not self.finalizing:
            self.deadline.current.cancel()

    async def _periodic_guard(self) -> None:
        if not isinstance(self.safety, SafetyGuard) or self.safety_trace is None:
            self._guard(self.config, self.files, periodic=True)
            return
        cfg = transport_config(self.config, self.adapter)
        if self.single:
            self.deadline.check()
        budget, safety = self.plan["experiment"]["budget"], self.safety

        def _collect() -> _SafetyReadings:
            if shutil.disk_usage(self.store.path).free < budget["min_disk_bytes"]:
                raise PreflightError("disk_safety_budget_reached")
            if memory_available() < budget["min_available_memory_bytes"]:
                raise PreflightError("memory_safety_budget_reached")
            if not is_local(cfg):
                self.deps.guard(cfg, self.files)
            return safety.collect_readings(periodic=True)

        await self.safety_trace.check_async(
            lambda: asyncio.to_thread(_collect), safety.apply_readings, safety, periodic=True
        )

    def _admit_batch_service(self) -> None:
        from inferyard.runtime.local_host import record_reuse

        if self.opts.service_binding is not None:
            self.store.observe("service_binding", self.opts.service_binding, stage="prepare")
        if not self.opts.diagnostic:
            require_review(self.loaded.bundle)
        record_reuse(self.store, self.opts.parent, self.config, self.lock, serial_continuation=True)
        binding = self.opts.service_binding
        if binding and self.opts.parent is None and binding.get("transition") == "same_process" and self.lock.state and self.lock.state.get("dirty"):
            raise PreflightError("dirty_service_requires_bound_recovery")

    def _enter_lock_and_admit(self) -> None:
        from inferyard.runtime.local_host import record_reuse

        if self.opts.host_lock is None:
            self.lock.__enter__()
            self.locked = True
        elif self.lock.fd is None:
            raise PreflightError("host_lock_not_held")
        if not self.single:
            self._admit_batch_service()
            return
        assert self.profile is not None
        record_reuse(self.store, self.opts.parent, self.config, self.lock)
        if self.profile.kind == "run" and not self.opts.diagnostic:
            self.profile.review(self.loaded.bundle)

    def _start_safety(self, local_engine: bool) -> None:
        from inferyard.runtime.local_host import safety_policy

        policy = safety_policy(self.plan, self.config) if local_engine else (None if self.single else self.plan["experiment"].get("safety"))
        if policy is not None:
            self.safety = getattr(self.deps, "safety", SafetyGuard)(policy, self.config, self.deps.environment)
            env_adm = self.plan["experiment"].get("environment_admission")
            if isinstance(self.safety, SafetyGuard) and isinstance(env_adm, dict):
                self.safety.environment_admission = env_adm
            self.safety_trace = SafetyTrace(self.store, policy["interval_seconds"])
            self.store.observe("safety_policy", self.safety.metadata(), stage="prepare")
        if not self.single or local_engine:
            self._guard_bound()
        if policy is not None:
            self.safety_stop_event = asyncio.Event()
            self.safety_task = asyncio.create_task(monitor(policy["interval_seconds"], self._periodic_guard, self._safety_stop, stop_event=self.safety_stop_event))

    def _record_environment_and_admit(self, local_engine: bool) -> None:
        self.identity["files"] = [asdict(f) for f in self.files]
        if not local_engine:
            manifest_rel = self.config["engine"].get("runtime_library_manifest")
            self.identity["runtime_library_hashes"] = read_json(Path(manifest_rel)) if manifest_rel else {}
        self.store.observe("environment", self.identity["environment"], stage="start")
        if local_engine:
            from inferyard.runtime.local_host import admit
            from inferyard.runtime.lock import process_start_ticks as lock_start_ticks

            admit(self.lock, self.config, self.bundle, self.identity, lock_start_ticks)

    def _setup_preflight_and_safety(self) -> None:
        from inferyard.platforms.identity import verify_process as orig_verify_process
        from inferyard.runtime import runner as runner_mod

        diag = self.opts.diagnostic or (self.single and self.profile is not None and self.profile.kind != "run")
        env_policy = self.plan["experiment"].get("environment_admission")
        self.identity, self.files = (
            self.deps.preflight(self.config, diagnostic=diag, environment_policy=env_policy)
            if self.deps.preflight is static_preflight else self.deps.preflight(self.config)
        )
        local_engine = is_local(self.config)
        default_preflight = self.deps.preflight is static_preflight and self.deps.guard is _default_guard
        has_proc = isinstance(self.identity.get("process"), dict) and "pid" in self.identity["process"]
        self.preflight_local_bound = local_engine and default_preflight and has_proc
        self.preflight_prism_bound = not local_engine and default_preflight and has_proc and runner_mod.verify_process is orig_verify_process
        self._start_safety(local_engine)
        self._record_environment_and_admit(local_engine)

    def _check_batch_workload(self, budgets: JSONRecord) -> JSONRecord:
        workload = next(w for w in self.plan["experiment"]["workloads"] if w["workload_id"] == self.trial["workload_id"])
        if not isinstance(workload, dict):
            raise TypeError("invalid_workload")
        source = "/lab/v1/token-budget" if self.config["engine"]["adapter"] in ("kvmem", "ninfer") else "apply-template+tokenize:add_special,parse_special"
        counts = bind_token_counts(self.store.selected, budgets, workload["output_budget_tokens"], source=source)
        target_check = check_input_target(workload, self.store.selected, counts)
        self.store.observe("input_target_check", target_check, stage="prepare")
        if target_check["status"] not in ("not_requested", "matched"):
            raise PreflightError("input_length_target_" + target_check["status"])
        return workload

    async def _prepare_adapter_and_budgets(self) -> tuple[JSONRecord, JSONRecord | None]:
        self.adapter = self.deps.adapter(self.identity["origin"], secret=self.secret)
        if self.preflight_local_bound and hasattr(self.adapter, "seed_verified_binding"):
            from inferyard.platforms.local_engines import verify_bound_service

            if getattr(self.adapter, "_verify_binding", None) is verify_bound_service:
                self.adapter.seed_verified_binding(self.config, self.identity["process"])
        self._guard_bound()
        if self.single:
            self.deadline.check()
        else:
            self.adapter.cache_protocol = self.store.cache_protocol
        single_kind = self.profile.kind if self.single and self.profile is not None else None
        await prepare_service(
            self.adapter, self.config, self.store, self.lock,
            recovery_confirm=self.opts.recovery_confirm, recovery_note=self.opts.recovery_note,
            single_kind=single_kind, idle_state=self.idle_state,
        )
        if getattr(self.adapter, "template_identity", None) is not None:
            self.identity["template_identity"] = self.adapter.template_identity
        budgets = await collect_budgets(
            self.adapter, self.config, self.bundle, self.store.selected,
            **({"kind": single_kind} if single_kind is not None else {}),
        )
        if self.single:
            self.deadline.check()
        self.store.observe("token_budgets", budgets, stage="prepare")
        return budgets, (None if self.single else self._check_batch_workload(budgets))

    async def _verify_end_service(self) -> None:
        if hasattr(self.adapter, "verify_service"):
            await self.adapter.verify_service(self.config["execution"]["idle_wait_seconds"])
            if self.safety is not None:
                self._guard(self.config, self.files, service=False, thermal=True)
        elif self.preflight_prism_bound:
            self._guard(self.config, self.files, service=True, thermal=True)
        elif self.safety is not None:
            self._guard(self.config, self.files, service=False, thermal=True)

    async def _run_probe_only(self, budgets: JSONRecord, workload: JSONRecord | None) -> None:
        await probe_service(
            self.execution, self.adapter, self.config, self.store, budgets, self.identity,
            output_budget_tokens=workload["output_budget_tokens"] if workload else None,
            check_budget=self.deadline.check,
        )
        if not self.store.has_observation("identity"):
            self.store.observe("identity", self.identity, stage="post_probe")
        self.reason = "check_only_no_formal_cases"

    async def _run_cases(self, budgets: JSONRecord, workload: JSONRecord | None) -> None:
        if self.single and self.profile is not None and self.profile.kind == "check":
            await self._run_probe_only(budgets, workload)
            return
        sleep_fn = self.profile.sleep if self.single and self.profile is not None else asyncio.sleep
        await warmup_and_baseline(self.execution, self.config, self.sampler, sleep=sleep_fn)
        if self.single:
            cases, duration_protocol, capacity_stop = self.bundle["cases"], None, None
        else:
            by_id = {c["case_id"]: c for c in self.bundle["cases"]}
            cases = [by_id[cid] for cid in self.store.selected]
            duration_protocol = self.store.duration_protocol
            capacity_stop = self.plan["experiment"].get("capacity_stop")
        await run_formal(
            self.execution, self.store, cases,
            duration_protocol=duration_protocol, capacity_stop=capacity_stop,
        )
        if self.single:
            self.deadline.check()
            if self.opts.diagnostic:
                self.code, self.reason = 3, "diagnostic_run_not_formal"

    async def _execute_workload(self, budgets: JSONRecord, workload: JSONRecord | None) -> None:
        self.sampler = self.deps.sampler(self.store, self.config)
        self.sampler.use_start_environment(self.identity["environment"])
        self.sampler_task = asyncio.create_task(self.sampler.run())
        self.execution = TrialRequests(
            self.store, self.config, self.bundle, self.adapter, self.sampler, self.sampler_task,
            self.lock, self._request_guard, self.files, scorer=self.deps.scorer,
        )
        self.deadline.execution = self.execution
        await self._run_cases(budgets, workload)
        await self._verify_end_service()

    def _handle_cancelled(self) -> None:
        self.code, self.reason = (
            (3, self.safety_reason) if self.safety_reason is not None
            else (3, self.deadline.reason) if self.deadline.expired
            else (130, "user_cancelled")
        )
        if not (self.single and self.idle_state is not None and self.idle_state.pending) or (self.lock.state and self.lock.state.get("dirty")):
            return
        try:
            kind = self.profile.kind if self.profile is not None else "run"
            self.lock.dirty(self.store.run_id, self.config["endpoint"], "initial_idle_unknown", kind=kind)
        except (EvidenceError, OSError) as exc:
            self.code, self.reason = 4, safe_reason(exc, "evidence_io_error")

    def _build_outcome(self) -> _TrialResult:
        if self.single:
            try:
                summary = read_trial(self.store.path)["summary"]
            except (EvidenceError, ContractError) as exc:
                self.code, self.reason, summary = 4, safe_reason(exc, "evidence_reconstruction_failed"), None
            if self.code == 0 and self.execution and self.execution.unscorable:
                self.code, self.reason = 3, "unscorable_case"
            return self.code, {"summary": summary, "reason": self.reason, "observation": observation_manifest(self.adapter)}, self.store.path
        readout, metadata = getattr(self.deps, "readout", None), {}
        data = readout(self.store) if readout is not None else read_trial(self.store.path, metadata=metadata)
        data["service_drain"] = metadata.get("service_drain")
        if self.code == 0 and self.execution and self.execution.unscorable:
            self.code = 3
        return self.code, data, self.store.path

    async def _finalize(self, budget_task: asyncio.Task[None]) -> None:
        self.finalizing = True
        budget_task.cancel()
        tasks: list[asyncio.Task[None]] = [budget_task]
        if self.safety_task is not None:
            if self.code == 0 and self.safety_stop_event is not None:
                self.safety_stop_event.set()
            else:
                self.safety_task.cancel()
            tasks.append(self.safety_task)
        await asyncio.gather(*tasks, return_exceptions=True)
        if self.code == 0 and self.safety_reason is not None:
            self.code, self.reason = 3, self.safety_reason
        self.code, self.reason = await finish_trial(
            self.store, self.adapter, self.sampler, self.sampler_task, self.identity, self.deps.environment,
            self.code, self.reason, lock=self.lock, locked=self.locked, safety=self.safety,
            started_at=self.started_at, allowed_seconds=self.allowed_seconds, single=self.single,
        )

    async def execute(self) -> _TrialResult:
        restore_signal = install_termination_handler() if self.single else None
        budget_task = asyncio.create_task(self.deadline.wait())
        try:
            self._enter_lock_and_admit()
            self._setup_preflight_and_safety()
            budgets, workload = await self._prepare_adapter_and_budgets()
            await self._execute_workload(budgets, workload)
        except asyncio.CancelledError:
            self._handle_cancelled()
        except UnsupportedFormat:
            raise
        except (PreflightError, ContractError) as exc:
            self.code = 3 if self.execution and self.execution.formal_started else 2
            self.reason = exc.reason if isinstance(exc, ContractError) else str(exc)
        except (EvidenceError, OSError) as exc:
            self.code, self.reason = 4, safe_reason(exc, "evidence_io_error")
        except _INTERNAL_TRIAL_ERRORS:
            self.code, self.reason = 4, "tool_internal_error"
        finally:
            try:
                await self._finalize(budget_task)
            finally:
                if restore_signal is not None:
                    restore_signal()
        return self._build_outcome()


async def run_trial(
    plan: JSONRecord, trial_id: str, loaded: LoadedConfig, output_root: Path, **kwargs: Unpack[_TrialKwargs],
) -> _TrialResult:
    return await _TrialRun(plan, trial_id, loaded, output_root, _TrialOptions(**kwargs)).execute()
