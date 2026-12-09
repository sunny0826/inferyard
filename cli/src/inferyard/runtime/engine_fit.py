"""Conservative serial diagnostics for externally managed local model services."""

from __future__ import annotations

import asyncio
import os
import platform
import re
import shutil
import time
import uuid
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING
from urllib.parse import urlsplit

from inferyard.adapters.engine_fit import FitClient, FitTransportError

if TYPE_CHECKING:
    from inferyard.application.types import CommandRequest
    from inferyard.contracts.json_digest import JSONRecord
from inferyard.analysis.engine_fit_artifacts import request_counts, write_checkpoint, seal_run
from inferyard.config.engine_fit import load_plan, request_rows
from inferyard.contracts.redaction import Redactor
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError, EvidenceError, PreflightError
from inferyard.evidence.storage import atomic_bytes
from inferyard.platforms.engine_fit import bind_service, check_service, host_identity, resource_snapshot
from inferyard.platforms.model_asset_manifest import runtime_manifest as _manifest
from inferyard.platforms.sensors_linux import LinuxSensors
from inferyard.provenance import tool_source_hash
from inferyard.runtime.lock import HostLock
from inferyard.runtime.signals import install_termination_handler

LIMITATIONS = [
    "diagnostic_requests_not_formal_benchmark_scores",
    "no_independent_effective_parameters_or_template_verification",
    "engine_version_is_server_reported_not_full_dependency_identity",
    "model_binding_is_startup_directory_not_observed_gpu_residency",
    "client_latency_without_observer_overhead_qualification",
    "resource_boundary_samples_not_request_peaks", "process_tree_rss_may_double_count_shared_pages",
    "gpu_memory_and_energy_not_collected", "no_winner_or_speedup_claim",
]


@dataclass(frozen=True, slots=True)
class FitOutcome:
    """Domain result of one engine-fit diagnostic run, before command presentation."""

    code: int
    run: dict
    details: dict


def _key(request):
    if request.api_key_env is None:
        return None
    if not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", request.api_key_env):
        raise ContractError("api_key_env", "invalid environment variable reference")
    key = os.environ.get(request.api_key_env)
    if not key or any(c in key for c in "\r\n"):
        raise PreflightError("api_key_environment_unavailable")
    return key


class Guard:
    def __init__(self, binding, plan, out):
        self.binding, self.parameters, self.out, self.last_sample = binding, plan["parameters"], out, None
        system = platform.system()
        if system == "Darwin":
            from inferyard.platforms.sensors_macos import MacSensors

            self.sensors = MacSensors()
        elif system == "Windows":
            from inferyard.platforms.engine_fit_windows import WindowsTemperature

            self.sensors = WindowsTemperature()
        else:
            self.sensors = LinuxSensors()
        self.sensors.sources = [s for s in self.sensors.sources if s["metric_name"] == "temperature"]

    def check(self, phase):
        self.last_sample = None
        check_service(self.binding)
        sample = resource_snapshot(self.binding)
        temperature = self.sensors.collect("engine_fit", None)
        self.last_sample = {
            **sample, "phase": phase, "disk_free_bytes": shutil.disk_usage(self.out).free,
            "temperature_samples": temperature,
            "temperature_missing_reason": None if any(s["value"] is not None for s in temperature) else "no_verified_temperature_source",
        }
        available, mem_threshold = sample["memory_available_bytes"], self.parameters["min_free_memory_bytes"]
        if mem_threshold is not None:
            if available is None:
                raise PreflightError("system_memory_unavailable")
            if available < mem_threshold:
                raise PreflightError("memory_safety_threshold_reached")
        if self.last_sample["disk_free_bytes"] < self.parameters["min_free_disk_bytes"]:
            raise PreflightError("disk_safety_threshold_reached")
        return self.last_sample


async def _guarded_completion(client, prompt, parameters, guard):
    task = asyncio.create_task(client.complete(prompt, parameters["max_tokens"], parameters["request_timeout_seconds"]))
    checking = None
    try:
        while not task.done():
            done, _ = await asyncio.wait({task}, timeout=0.5)
            if not done:
                checking = asyncio.create_task(asyncio.to_thread(guard.check, "in_flight"))
                await asyncio.shield(checking)
        return await task
    finally:
        if not task.done():
            task.cancel()
        await asyncio.gather(task, *([checking] if checking is not None else ()), return_exceptions=True)


async def _completed_idle(client, guard):
    """Allow asynchronous gauges to catch up only after our protocol completed."""
    deadline = time.monotonic() + 10
    while True:
        guard.check("draining")
        if (remaining := deadline - time.monotonic()) <= 0:
            raise PreflightError("engine_not_idle_after_completion")
        try:
            async with asyncio.timeout(remaining):
                observed = await client.idle()
        except TimeoutError as exc:
            raise PreflightError("engine_not_idle_after_completion") from exc
        if observed["idle"]:
            return observed
        await asyncio.sleep(min(0.5, max(0, deadline - time.monotonic())))


def _snapshot(out, rows):
    atomic_bytes(out / "requests.json", json_bytes(rows), overwrite=True)


@dataclass(slots=True)
class _FitSession:
    request: CommandRequest
    plan: JSONRecord
    system: str
    binding: JSONRecord
    endpoint: JSONRecord
    recovering: bool
    redactor: Redactor
    lock: HostLock


def _prepare_fit_session(
    request: CommandRequest, plan: JSONRecord, key: str | None, lock: HostLock
) -> _FitSession:
    system = platform.system()
    if host_identity()["sha256"] != plan["host"]["sha256"]:
        raise PreflightError("engine_fit_host_changed")
    if _manifest(plan) != plan["model"]:
        raise PreflightError("engine_fit_model_changed")
    binding = bind_service(
        request.fit_engine, Path(plan["model"]["path"]), request.server_pid, request.endpoint_url
    )
    endpoint = {
        "url": binding["origin"],
        "server_pid": binding["pid"],
        "process_start_ticks": binding["start_ticks"],
    }
    recovering = bool(lock.state and lock.state["dirty"])
    if recovering:
        lock.verify_manual_recovery(request.recovery_confirm, request.recovery_note, endpoint)
    elif request.recovery_confirm:
        raise PreflightError("unexpected_recovery_confirmation")
    redactor = Redactor([key] if key else [])
    if redactor.clean(plan) != plan or redactor.clean(request.fit_served_model) != request.fit_served_model:
        raise PreflightError("credential_in_frozen_input")
    return _FitSession(
        request=request, plan=plan, system=system, binding=binding,
        endpoint=endpoint, recovering=recovering, redactor=redactor, lock=lock,
    )


def _build_fit_run_doc(
    session: _FitSession,
    service: JSONRecord,
    idle: JSONRecord,
    initial_sample: JSONRecord,
) -> JSONRecord:
    plan, system, redactor = session.plan, session.system, session.redactor
    run = {
        "schema_version": 3,
        "definition": "engine_fit_run.v2" if system == "Darwin" else "engine_fit_run.v1",
        "run_id": uuid.uuid4().hex,
        "plan_id": plan["plan_id"],
        "engine": getattr(session.request, "fit_engine"),
        "diagnostic": True,
        "performance_comparison_qualified": False,
        "completeness": "incomplete",
        "stop_reason": None,
        "binding": session.binding,
        "service": {
            **redactor.clean(service),
            "measurement_source_sha256": tool_source_hash(),
            "idle_before": redactor.clean(idle),
        },
        "resources": [initial_sample],
        "counts": {},
        "limitations": list(LIMITATIONS),
    }
    if plan["definition"] != "engine_fit_plan.v1":
        run["definition"] = {
            "engine_fit_plan.v2": "engine_fit_run.v3",
            "engine_fit_plan.v4": "engine_fit_run.v5",
        }[plan["definition"]]
        run["platform"] = system
        run["service"].setdefault("version_missing_reason", None)
    if system == "Windows":
        from inferyard.contracts.json_digest import WINDOWS_LIMITATIONS

        run["definition"] = "engine_fit_run.v6"
        run["limitations"].remove("model_binding_is_startup_directory_not_observed_gpu_residency")
        run["limitations"].extend(WINDOWS_LIMITATIONS)
    if plan["parameters"].get("memory_stop_override_reason") is not None:
        run["limitations"].append("memory_stop_explicitly_disabled")
    if system == "Darwin":
        run["limitations"].append("process_architecture_and_metal_backend_not_independently_verified")
    return run


async def _execute_fit_row(
    session: _FitSession,
    client: FitClient,
    guard: Guard,
    run: JSONRecord,
    rows: list[JSONRecord],
    row: JSONRecord,
) -> None:
    out = getattr(session.request, "out")
    sample = guard.check("before:" + row["request_id"])
    run["resources"].append(sample)
    idle_before = await client.idle()
    sample["idle"] = session.redactor.clean(idle_before)
    if not idle_before["idle"]:
        raise PreflightError("engine_not_idle")
    row.update(status="invalid", reason="request_in_flight")
    _snapshot(out, rows)
    session.lock.dirty(run["run_id"], session.endpoint, row["request_id"], kind="engine-fit")
    prompts = {case["id"]: case["prompt"] for case in session.plan["cases"]}
    response = await _guarded_completion(client, prompts[row["case_id"]], session.plan["parameters"], guard)
    row.update(status="completed", reason=None, response=session.redactor.clean(response))
    if session.redactor.changed and "output_credential_redacted" not in run["limitations"]:
        run["limitations"].append("output_credential_redacted")
    _snapshot(out, rows)
    check_service(session.binding)
    idle_after = await _completed_idle(client, guard)
    session.lock.clean()
    run["resources"].append({**guard.check("after:" + row["request_id"]), "idle": session.redactor.clean(idle_after)})


def _record_fit_failure(
    exc: BaseException,
    run: JSONRecord,
    current: JSONRecord | None,
    guard: Guard,
) -> int:
    if isinstance(exc, asyncio.CancelledError):
        code, stop, status = 130, "cancelled", "cancelled"
    elif isinstance(exc, FitTransportError):
        code, stop, status = 3, exc.reason, "failed"
    elif isinstance(exc, PreflightError):
        code, stop, status = 3, str(exc), "cancelled"
        if current and guard.last_sample is not None:
            run["resources"].append({**guard.last_sample, "phase": "stop:" + current["request_id"]})
    else:
        code, stop, status = 4, "evidence_or_io_error", "invalid"
    run["stop_reason"] = stop
    if current and current["reason"] == "request_in_flight":
        current.update(status=status, reason=stop)
    return code


async def _run_fit_rows(
    session: _FitSession,
    client: FitClient,
    guard: Guard,
    run: JSONRecord,
    rows: list[JSONRecord],
) -> int:
    current = None
    try:
        for row in rows:
            current = row
            await _execute_fit_row(session, client, guard, run, rows, row)
            current = None
        if _manifest(session.plan) != session.plan["model"]:
            raise PreflightError("engine_fit_model_changed")
        return 0
    except (asyncio.CancelledError, FitTransportError, PreflightError, EvidenceError, OSError) as exc:
        return _record_fit_failure(exc, run, current, guard)


def _finalize_fit_run(
    session: _FitSession, run: JSONRecord, rows: list[JSONRecord], code: int
) -> tuple[int, JSONRecord, JSONRecord]:
    for row in rows:
        if row["status"] == "not_executed" and run["stop_reason"]:
            row["reason"] = run["stop_reason"]
    run.update(counts=request_counts(rows), completeness="complete" if code == 0 else "incomplete")
    if session.lock.state and session.lock.state["dirty"]:
        run["limitations"].append("dirty_service_requires_manual_restart_and_recovery")
    try:
        seal_run(getattr(session.request, "out"), session.plan, run, rows)
    except (EvidenceError, OSError):
        if not session.lock.state or not session.lock.state["dirty"]:
            session.lock.dirty(run["run_id"], session.endpoint, rows[-1]["request_id"], kind="engine-fit")
        raise
    details = {
        "counts": run["counts"],
        "stop_reason": run["stop_reason"],
        "performance_comparison_qualified": False,
    }
    if session.lock.state and session.lock.state["dirty"]:
        details["recovery_token"] = session.lock.state["dirty_token"]
    return code, run, details


async def _run(
    request: CommandRequest, plan: JSONRecord, key: str | None, lock: HostLock
) -> tuple[int, JSONRecord, JSONRecord]:
    session = _prepare_fit_session(request, plan, key, lock)
    async with FitClient(request.fit_engine, session.binding["origin"], request.fit_served_model, key) as client:
        pinned = getattr(client, "origin", None)
        if isinstance(pinned, str) and urlsplit(pinned).hostname != session.binding["address"]:
            raise PreflightError("engine_fit_service_identity_changed")
        try:
            service, idle = await client.inspect(), await client.idle()
        except FitTransportError as exc:
            raise PreflightError(exc.reason) from exc
        if not idle["idle"]:
            raise PreflightError("engine_not_idle")
        check_service(session.binding)
        if session.recovering:
            lock.clean()
        request.out.parent.mkdir(parents=True, exist_ok=True)
        guard = Guard(session.binding, plan, request.out.parent)
        initial_sample = guard.check("before_run")
        request.out.mkdir(mode=0o700)
        guard.out = request.out
        rows = request_rows(plan)
        atomic_bytes(request.out / "plan.json", json_bytes(plan))
        _snapshot(request.out, rows)
        run = _build_fit_run_doc(session, service, idle, initial_sample)
        write_checkpoint(request.out, plan, run, rows)
        code = await _run_fit_rows(session, client, guard, run, rows)
        return _finalize_fit_run(session, run, rows, code)


async def _with_signals(request, plan, key, lock):
    restore = install_termination_handler()
    try:
        return await _run(request, plan, key, lock)
    finally:
        restore()


def _validate_fit_engine_platform(system: str, fit_engine: str) -> None:
    if system not in ("Linux", "Darwin", "Windows"):
        raise PreflightError("engine_fit_live_requires_supported_native_platform")
    if system == "Windows" and fit_engine != "llama-cpp":
        raise PreflightError("engine_fit_windows_engine_unavailable")
    if fit_engine == "ollama":
        raise PreflightError("ollama_service_idle_observation_unavailable")
    if fit_engine == "mlx-lm" and system != "Darwin":
        raise PreflightError("engine_fit_engine_requires_native_macos")


def _validate_fit_plan_targets(request: CommandRequest, plan: JSONRecord, system: str) -> None:
    if system == "Windows" and (plan["definition"] == "engine_fit_plan.v1" or plan["model"].get("kind") != "gguf"):
        raise PreflightError("engine_fit_windows_single_gguf_required")
    if request.fit_engine not in plan["engines"]:
        raise PreflightError("engine_not_in_frozen_plan")
    if request.out.exists() or request.out.is_symlink():
        raise PreflightError("output_directory_exists")
    if request.out.resolve().is_relative_to(Path(plan["model"]["path"]).resolve()):
        raise PreflightError("output_inside_model_directory")
    if not request.fit_served_model or len(request.fit_served_model) > 512:
        raise PreflightError("invalid_served_model")


def execute(request: CommandRequest) -> FitOutcome:
    system = platform.system()
    _validate_fit_engine_platform(system, request.fit_engine)
    plan = load_plan(request.frozen_plan)
    _validate_fit_plan_targets(request, plan, system)
    key = _key(request)
    with HostLock() as lock:
        code, run, details = asyncio.run(_with_signals(request, plan, key, lock))
    return FitOutcome(code=code, run=run, details=details)
