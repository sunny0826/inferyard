"""A complete fixed-trial lifecycle on a manually prepared local service."""

import asyncio
import os
import shutil
import time
from dataclasses import asdict, dataclass
from pathlib import Path

from inferyard.analysis.input_lengths import bind_token_counts, check_input_target
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.config.bundle import require_review
from inferyard.config.plan_inputs import validate_workload_inputs
from inferyard.contracts.engine_profiles import is_local
from inferyard.errors import ContractError, EvidenceError, PreflightError, UnsupportedFormat
from inferyard.contracts.error_reasons import safe_reason
from inferyard.evidence.journal import TrialJournal, trial_for, trial_inputs
from inferyard.analysis.ledger import read_trial
from inferyard.contracts.redaction import Redactor
from inferyard.evidence.storage import read_json
from inferyard.evidence.token_budgets import collect_budgets
from inferyard.platforms.identity import memory_available, process_start_ticks, static_preflight
from inferyard.platforms.resources import ResourceSampler
from inferyard.registry import WINDOWS_BATCH_ADAPTERS, adapter_factory
from inferyard.runtime.request_execution import TrialRequests
from inferyard.runtime.runner import (
    Dependencies,
    _guard as _default_guard,
    read_configuration_source,
    transport_config,
)
from inferyard.runtime.safety import SafetyGuard, monitor
from inferyard.runtime.safety_trace import SafetyTrace
from inferyard.runtime.service_observation import observation_manifest
from inferyard.runtime.signals import install_termination_handler
from inferyard.runtime.trial_finalization import finish_trial
from inferyard.runtime.trial_lifecycle import (
    InitialIdle,
    prepare_service,
    probe_service,
    run_formal,
    warmup_and_baseline,
)
from inferyard.runtime.trial_profile import SingleProfile, TrialDeadline


@dataclass
class TrialDependencies(Dependencies):
    scorer: object = score_case
    sampler: object = ResourceSampler
    safety: object = SafetyGuard
    journal: object = TrialJournal
    readout: object = None


async def run_trial(
    plan,
    trial_id,
    loaded,
    output_root,
    *,
    parent=None,
    resume_case_ids=(),
    diagnostic=False,
    recovery_confirm=None,
    recovery_note=None,
    dependencies=None,
    host_lock=None,
    service_binding=None,
    wall_budget_seconds=None,
    scoring_context=None,
    source_identity=None,
    profile: SingleProfile | None = None,
):
    single = profile is not None
    if (
        not single
        and os.name == "nt"
        and dependencies is None
        and loaded.config.to_dict()["engine"]["adapter"] not in WINDOWS_BATCH_ADAPTERS
    ):
        raise PreflightError("windows_phase2_live_not_supported")
    config, bundle = loaded.config.to_dict(), loaded.bundle.to_dict()
    deps = dependencies or TrialDependencies(adapter=adapter_factory(config["engine"]["adapter"]))
    if single:
        store = profile.store
        started_at, allowed_seconds, secret = (
            profile.started_at,
            profile.allowed_seconds,
            profile.secret,
        )
    else:
        trial = trial_for(plan, trial_id)
        allowed_seconds = (
            min(trial["total_budget_seconds"], wall_budget_seconds)
            if wall_budget_seconds is not None
            else trial["total_budget_seconds"]
        )
        if allowed_seconds <= 0:
            raise PreflightError("experiment_wall_budget_exhausted")
        started_at = time.monotonic()
        secret_name = config["endpoint"].get("api_key_env")
        secret = os.environ.get(secret_name) if secret_name else None
        if secret_name and not secret:
            raise PreflightError("credential_reference_unavailable")
        configuration_source = read_configuration_source(loaded)
        _, workload = trial_inputs(
            plan, trial_id, config, bundle, resume_case_ids=resume_case_ids, parent=parent
        )
        validate_workload_inputs(
            workload, config, bundle, experiment_profile=plan["experiment"].get("profile")
        )
        journal_cls = getattr(deps, "journal", TrialJournal)
        journal_extra = (
            {
                "pre_encoded_config": loaded.config.to_bytes(),
                "pre_encoded_bundle": loaded.bundle.to_bytes(),
            }
            if journal_cls is TrialJournal
            else {}
        )
        store = journal_cls(
            output_root,
            plan,
            trial_id,
            config,
            bundle,
            redactor=Redactor([secret] if secret else []),
            parent=parent,
            resume_case_ids=resume_case_ids,
            diagnostic=diagnostic,
            scoring_context=scoring_context or ScoringContext(),
            source_identity=source_identity,
            configuration_source=configuration_source,
            **journal_extra,
        )
    lock, locked = host_lock or deps.lock(), False
    adapter = sampler = sampler_task = execution = None
    identity, reason, code = {}, "plan_finished", 0
    safety = safety_task = safety_reason = safety_trace = None
    restore_signal = install_termination_handler() if single else None
    deadline = TrialDeadline(started_at, allowed_seconds, profile=profile)
    current = deadline.current
    idle_state = InitialIdle() if single else None

    def check_guard(config, files, *, periodic=False, service=True, thermal=False):
        config = transport_config(config, adapter)
        if single:
            deadline.check()
        if single and not is_local(config):
            deadline.check()
            deps.guard(config, files)
            deadline.check()
            return
        budget = plan["experiment"]["budget"]
        if shutil.disk_usage(store.path).free < budget["min_disk_bytes"]:
            raise PreflightError("disk_safety_budget_reached")
        if memory_available() < budget["min_available_memory_bytes"]:
            raise PreflightError("memory_safety_budget_reached")
        if not (is_local(config) and periodic):
            if service:
                deps.guard(config, files)
            elif not all(item.unchanged() for item in files):
                # Incarnation-checked paths verify full binding at preflight and trial seal.
                raise PreflightError("identity_file_changed")
        if safety is not None:
            if thermal and isinstance(safety, SafetyGuard):
                safety.check(periodic=periodic, include_thermal=True)
            else:
                safety.check(periodic=periodic)

    def guard(config, files, *, periodic=False, service=True, thermal=False):
        if safety_trace is None:
            return check_guard(config, files, periodic=periodic, service=service, thermal=thermal)
        return safety_trace.check(
            lambda: check_guard(
                config, files, periodic=periodic, service=service, thermal=thermal
            ),
            safety,
            periodic=periodic,
        )

    def safety_stop(value):
        nonlocal safety_reason
        safety_reason = value
        if execution is not None:
            execution.cancellation_reason = value
        current.cancel()

    budget_task = asyncio.create_task(deadline.wait())
    try:
        if host_lock is None:
            lock.__enter__()
            locked = True
        elif lock.fd is None:
            raise PreflightError("host_lock_not_held")
        from inferyard.config.environment_binding import run_preflight
        from inferyard.runtime.service_reuse import record_reuse

        if single:
            record_reuse(store, parent, config, lock)
            if profile.kind == "run" and not diagnostic:
                profile.review(loaded.bundle)
        else:
            if service_binding is not None:
                store.observe("service_binding", service_binding, stage="prepare")
            if not diagnostic:
                require_review(loaded.bundle)
            record_reuse(store, parent, config, lock, serial_continuation=True)
            if (
                service_binding
                and parent is None
                and service_binding.get("transition") == "same_process"
                and lock.state
                and lock.state.get("dirty")
            ):
                raise PreflightError("dirty_service_requires_bound_recovery")
        identity, files = run_preflight(
            deps.preflight,
            config,
            diagnostic=diagnostic or (single and profile.kind != "run"),
            policy=plan["experiment"].get("environment_admission"),
        )
        from inferyard.platforms.identity import verify_process as _orig_verify_process
        from inferyard.runtime import runner as _runner_mod

        preflight_local_bound = (
            is_local(config)
            and deps.preflight is static_preflight
            and deps.guard is _default_guard
            and isinstance(identity.get("process"), dict)
            and "pid" in identity["process"]
        )
        preflight_prism_bound = (
            not is_local(config)
            and deps.preflight is static_preflight
            and deps.guard is _default_guard
            and _runner_mod.verify_process is _orig_verify_process
            and isinstance(identity.get("process"), dict)
            and "pid" in identity["process"]
        )

        def _confirm_local_incarnation() -> None:
            proc_info = identity["process"]
            for row in (proc_info, *proc_info.get("workers", ())):
                if process_start_ticks(row["pid"]) != row["start_ticks"]:
                    raise PreflightError("local_engine_bound_service_changed")

        def _confirm_prism_incarnation() -> None:
            proc_info = identity["process"]
            if process_start_ticks(proc_info["pid"]) != proc_info["start_ticks"]:
                raise PreflightError("service_process_identity_changed")

        policy = None if single else plan["experiment"].get("safety")
        if is_local(config):
            from inferyard.runtime.local_profile import safety_policy

            policy = safety_policy(plan, config)
        if policy is not None:
            safety = getattr(deps, "safety", SafetyGuard)(policy, config, deps.environment)
            if isinstance(safety, SafetyGuard):
                safety.environment_admission = plan["experiment"].get("environment_admission")
            safety_trace = SafetyTrace(store, policy["interval_seconds"])
            store.observe("safety_policy", safety.metadata(), stage="prepare")
        if not single or is_local(config):
            if preflight_local_bound:
                _confirm_local_incarnation()
                guard(config, files, service=False)
            elif preflight_prism_bound:
                _confirm_prism_incarnation()
                guard(config, files, service=False)
            else:
                guard(config, files)
        if policy is not None:
            safety_task = asyncio.create_task(
                monitor(
                    policy["interval_seconds"],
                    lambda: guard(config, files, periodic=True),
                    safety_stop,
                )
            )
        identity["files"] = [asdict(f) for f in files]
        if not is_local(config):
            manifest_rel = config["engine"].get("runtime_library_manifest")
            identity["runtime_library_hashes"] = (
                read_json(Path(manifest_rel)) if manifest_rel else {}
            )
        store.observe("environment", identity["environment"], stage="start")
        if is_local(config):
            from inferyard.runtime.local_host import admit
            from inferyard.runtime.lock import process_start_ticks as lock_start_ticks

            admit(lock, config, bundle, identity, lock_start_ticks)
        adapter = deps.adapter(identity["origin"], secret=secret)
        if preflight_local_bound and hasattr(adapter, "seed_verified_binding"):
            from inferyard.platforms.local_engines import verify_bound_service

            if getattr(adapter, "_verify_binding", None) is verify_bound_service:
                adapter.seed_verified_binding(config, identity["process"])
        if preflight_local_bound:
            _confirm_local_incarnation()
            guard(config, files, service=False)
        elif preflight_prism_bound:
            _confirm_prism_incarnation()
            guard(config, files, service=False)
        else:
            guard(config, files)
        if single:
            deadline.check()
        else:
            adapter.cache_protocol = store.cache_protocol
        await prepare_service(
            adapter,
            config,
            store,
            lock,
            recovery_confirm=recovery_confirm,
            recovery_note=recovery_note,
            single_kind=profile.kind if single else None,
            idle_state=idle_state,
        )
        if getattr(adapter, "template_identity", None) is not None:
            identity["template_identity"] = adapter.template_identity
        by_id = {c["case_id"]: c for c in bundle["cases"]}
        budgets = await collect_budgets(
            adapter,
            config,
            bundle,
            store.selected,
            **({"kind": profile.kind} if single else {}),
        )
        if single:
            deadline.check()
        store.observe("token_budgets", budgets, stage="prepare")
        workload = None
        if not single:
            workload = next(
                w
                for w in plan["experiment"]["workloads"]
                if w["workload_id"] == trial["workload_id"]
            )
            counts = bind_token_counts(
                store.selected,
                budgets,
                workload["output_budget_tokens"],
                source="/lab/v1/token-budget"
                if config["engine"]["adapter"] in ("kvmem", "ninfer")
                else "apply-template+tokenize:add_special,parse_special",
            )
            target_check = check_input_target(workload, store.selected, counts)
            store.observe("input_target_check", target_check, stage="prepare")
            if target_check["status"] not in ("not_requested", "matched"):
                raise PreflightError("input_length_target_" + target_check["status"])
        sampler = deps.sampler(store, config)
        sampler.use_start_environment(identity["environment"])
        sampler_task = asyncio.create_task(sampler.run())
        def request_guard(cfg, fls, *, service=True):
            if preflight_prism_bound and service:
                _confirm_prism_incarnation()
                return guard(cfg, fls, service=False)
            return guard(cfg, fls, service=service)

        execution = TrialRequests(
            store,
            config,
            bundle,
            adapter,
            sampler,
            sampler_task,
            lock,
            request_guard,
            files,
            scorer=deps.scorer,
        )
        deadline.execution = execution
        if single and profile.kind == "check":
            await probe_service(
                execution,
                adapter,
                config,
                store,
                budgets,
                identity,
                output_budget_tokens=workload["output_budget_tokens"] if workload else None,
                check_budget=deadline.check,
            )
            if not store.has_observation("identity"):
                store.observe("identity", identity, stage="post_probe")
            reason = "check_only_no_formal_cases"
        else:
            await warmup_and_baseline(
                execution, config, sampler, sleep=profile.sleep if single else asyncio.sleep
            )
            await run_formal(
                execution,
                store,
                bundle["cases"] if single else [by_id[cid] for cid in store.selected],
                duration_protocol=None if single else store.duration_protocol,
                capacity_stop=None if single else plan["experiment"].get("capacity_stop"),
            )
            if single:
                deadline.check()
                if diagnostic:
                    code, reason = 3, "diagnostic_run_not_formal"
        if hasattr(adapter, "verify_service"):
            # Requests only re-checked process incarnations; prove the full binding still holds.
            await adapter.verify_service(config["execution"]["idle_wait_seconds"])
            if safety is not None:
                guard(config, files, service=False, thermal=True)
        elif preflight_prism_bound:
            guard(config, files, service=True, thermal=True)
        elif safety is not None:
            guard(config, files, service=False, thermal=True)
    except asyncio.CancelledError:
        code, reason = (
            (3, safety_reason)
            if safety_reason is not None
            else (3, deadline.reason)
            if deadline.expired
            else (130, "user_cancelled")
        )
        if single and idle_state.pending and not (lock.state and lock.state.get("dirty")):
            try:
                lock.dirty(
                    store.run_id, config["endpoint"], "initial_idle_unknown", kind=profile.kind
                )
            except (EvidenceError, OSError) as exc:
                code, reason = 4, safe_reason(exc, "evidence_io_error")
    except UnsupportedFormat:
        raise
    except (PreflightError, ContractError) as exc:
        code = 3 if execution and execution.formal_started else 2
        reason = exc.reason if isinstance(exc, ContractError) else str(exc)
    except (EvidenceError, OSError) as exc:
        code, reason = 4, safe_reason(exc, "evidence_io_error")
    except Exception:
        code, reason = 4, "tool_internal_error"
    finally:
        try:
            budget_task.cancel()
            if safety_task is not None:
                safety_task.cancel()
            await asyncio.gather(
                budget_task, *([safety_task] if safety_task else []), return_exceptions=True
            )
            code, reason = await finish_trial(
                store,
                adapter,
                sampler,
                sampler_task,
                identity,
                deps.environment,
                code,
                reason,
                lock=lock,
                locked=locked,
                safety=safety,
                started_at=started_at,
                allowed_seconds=allowed_seconds,
                single=single,
            )
        finally:
            if restore_signal is not None:
                restore_signal()
    if single:
        try:
            summary = read_trial(store.path)["summary"]
        except (EvidenceError, ContractError) as exc:
            code, reason, summary = 4, safe_reason(exc, "evidence_reconstruction_failed"), None
        if code == 0 and execution and execution.unscorable:
            code, reason = 3, "unscorable_case"
        return (
            code,
            {"summary": summary, "reason": reason, "observation": observation_manifest(adapter)},
            store.path,
        )
    readout = getattr(deps, "readout", None)
    metadata = {}
    data = readout(store) if readout is not None else read_trial(store.path, metadata=metadata)
    data["service_drain"] = metadata.get("service_drain")
    if code == 0 and execution and execution.unscorable:
        code = 3
    return code, data, store.path
