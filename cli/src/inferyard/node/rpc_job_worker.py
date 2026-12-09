"""Single-job validation, allocation, and execution workers invoked by Go inferyardd."""

from __future__ import annotations

import asyncio
import os
import shutil
import signal
import uuid
from collections.abc import Awaitable, Callable
from contextlib import suppress
from dataclasses import asdict
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.contracts.node_protocol import (
    CANCEL_MARKER_FILENAME,
    EVENT_JOB_UPDATED,
    JOB_ACTION_CANDIDATE_RUN,
    JOB_ACTION_CONTEXT_SPEED,
)
from inferyard.contracts.validation import Document
from inferyard.errors import PreflightError
from inferyard.node._common import (
    SAFE_ID_CHARS,
    now_iso,
    read_json_dict,
    set_status,
    write_atomic_json,
)
from inferyard.node._job_snapshot import (
    _prepare_rerun_binding,
    _validate_frozen_plan,
    _validate_loopback,
    load_prepared_command_request,
    save_prepared_command_request,
)
from inferyard.node.job_context_speed import (
    build_initial_speed_record,
    run_context_speed_job,
    validate_context_speed_params,
)
from inferyard.node.job_orchestrator import (
    build_initial_candidate_record,
    run_candidate_job,
    validate_candidate_run_params,
)
from inferyard.node.service_supervisor import ServiceSupervisor
from inferyard.platforms.identity import process_start_ticks
from inferyard.provisioning.preparation_io import PreparationError

if TYPE_CHECKING:
    from inferyard.application.types import CommandRequest
    from inferyard.contracts.json_digest import JSONRecord

ServiceRecordMap = dict[str, "JSONRecord"]
PreparedJobTuple = tuple[str, Path, "JSONRecord", "JSONRecord"]


def _live_service_records(state_dir: Path) -> ServiceRecordMap:
    root = state_dir / "services"
    if not root.is_dir():
        return {}
    out: ServiceRecordMap = {}
    for entry in sorted(root.iterdir()):
        rec = read_json_dict(entry / "receipt.json")
        if rec is None or not isinstance(rec.get("service_id"), str):
            continue
        rec_obj: JSONRecord = dict(rec)
        _refresh_service_liveness(rec_obj)
        out[str(rec_obj["service_id"])] = rec_obj
    return out


def _refresh_service_liveness(rec: JSONRecord) -> None:
    if rec.get("status") not in ("starting", "running"):
        return
    pid, ticks = rec.get("pid"), rec.get("start_ticks")
    if type(pid) is not int or type(ticks) is not int:
        rec["status"] = "exited"
        return
    try:
        if process_start_ticks(pid) != ticks:
            rec["status"] = "exited"
    except (OSError, PreflightError):
        rec["status"] = "exited"


def _service_endpoint(services: ServiceRecordMap, service_id: str) -> JSONRecord:
    rec = services.get(service_id)
    if rec is None:
        raise ValueError("unknown service_id")
    if rec.get("status") != "running":
        raise ValueError("service_not_running")
    return {
        "url": f"http://127.0.0.1:{rec['port']}",
        "server_pid": rec["pid"],
        "process_start_ticks": rec["start_ticks"],
        "served_model": str(rec.get("served_model") or ""),
    }


def _resolve_endpoint_override(services: ServiceRecordMap, params: JSONRecord) -> JSONRecord | None:
    if params.get("service_id"):
        return _service_endpoint(services, str(params["service_id"]))
    if params.get("endpoint_url") is not None:
        _validate_loopback(str(params["endpoint_url"]))
        return {"url": str(params["endpoint_url"]), "server_pid": params.get("server_pid")}
    return None


def _default_running_endpoint(services: ServiceRecordMap) -> JSONRecord | None:
    for sid in sorted(services):
        if services[sid].get("status") == "running":
            with suppress(ValueError):
                return _service_endpoint(services, sid)
    return None


def _resolve_rerun_endpoint_and_binding(
    job_dir: Path,
    from_run: Path,
    endpoint_override: JSONRecord | None,
    binding_path: Path | None,
    services: ServiceRecordMap,
) -> tuple[JSONRecord, Path | None]:
    endpoint = endpoint_override
    if endpoint is None or endpoint.get("server_pid") is None:
        endpoint = _default_running_endpoint(services)
        if endpoint is None or endpoint.get("server_pid") is None:
            raise ValueError("running service is required for remote rerun")
    if binding_path is None:
        binding_path = _prepare_rerun_binding(job_dir, from_run, endpoint)
    return endpoint, binding_path


def _build_resume_or_rerun_request(
    jobs_root: Path,
    job_id: str,
    action: str,
    params: JSONRecord,
    services: ServiceRecordMap,
) -> tuple[CommandRequest, JSONRecord]:
    from inferyard.application.types import CommandRequest

    endpoint_override = _resolve_endpoint_override(services, params)
    from_run = Path(str(params["from_run"]))
    raw_binding = params.get("service_binding_path")
    binding_path = Path(str(raw_binding)) if raw_binding else None
    effective: JSONRecord = dict(params)
    if action == "rerun":
        endpoint_override, binding_path = _resolve_rerun_endpoint_and_binding(
            jobs_root / job_id, from_run, endpoint_override, binding_path, services
        )
        if binding_path is not None:
            effective["service_binding_path"] = str(binding_path)
    raw_pid = endpoint_override.get("server_pid") if endpoint_override else None
    return (
        CommandRequest(
            "resume" if action == "resume" else "run",
            from_run=from_run,
            endpoint_url=str(endpoint_override["url"]) if endpoint_override else None,
            server_pid=raw_pid if isinstance(raw_pid, int) else None,
            service_binding_path=binding_path,
            output_root=jobs_root / job_id / "results",
        ),
        effective,
    )


def _apply_endpoint_override(config: JSONRecord, endpoint_override: JSONRecord | None) -> None:
    raw_ep = config.get("endpoint")
    if not isinstance(raw_ep, dict):
        return
    if endpoint_override is not None:
        endpoint: JSONRecord = dict(endpoint_override)
    else:
        endpoint = dict(raw_ep)
        _validate_loopback(str(endpoint.get("url") or ""))
    raw_ep.update({k: v for k, v in endpoint.items() if k != "served_model" and v is not None})


def _build_job_command_request(
    jobs_root: Path,
    job_id: str,
    params: JSONRecord,
    services: ServiceRecordMap,
) -> tuple[CommandRequest, JSONRecord]:
    from inferyard.application.types import CommandRequest
    from inferyard.config.loader import load_config

    action = str(params.get("action") or "start").strip().lower()
    if action in ("resume", "rerun") and params.get("from_run"):
        return _build_resume_or_rerun_request(jobs_root, job_id, action, params, services)

    endpoint_override = _resolve_endpoint_override(services, params)
    output_root = jobs_root / job_id / "results"
    config_path = params.get("config") or params.get("config_path")
    if not isinstance(config_path, str):
        raise ValueError("job config path is required")
    loaded = load_config(config_path)
    config = loaded.config.to_dict()
    _apply_endpoint_override(config, endpoint_override)
    config["output"]["root"] = str(output_root)
    loaded = type(loaded)(
        loaded.source,
        Document.parse("config", config),
        loaded.bundle,
        source_data=loaded.source_data,
        source_media_type=loaded.source_media_type,
        source_missing_reason=loaded.source_missing_reason,
    )
    frozen = params.get("frozen_plan")
    if frozen:
        _validate_frozen_plan(Path(str(frozen)), endpoint_override)
    return (
        CommandRequest(
            "run",
            config=loaded,
            frozen_plan=Path(str(frozen)) if frozen else None,
            output_root=output_root,
        ),
        dict(params),
    )


def _allocate_job_dir(jobs_root: Path, params: JSONRecord, reserved: set[str]) -> tuple[str, Path]:
    job_id = params.get("job_id") or uuid.uuid4().hex
    if not isinstance(job_id, str) or not job_id or job_id in reserved:
        raise ValueError("invalid or duplicate job_id")
    if any(ch not in SAFE_ID_CHARS for ch in job_id) or job_id in (".", ".."):
        raise ValueError("invalid job_id")
    job_dir = jobs_root / job_id
    if job_dir.exists():
        raise ValueError("invalid or duplicate job_id")
    job_dir.mkdir(parents=True, exist_ok=False)
    reserved.add(job_id)
    return job_id, job_dir


def _prepare_single_standard_job(
    jobs_root: Path,
    item: JSONRecord,
    services: ServiceRecordMap,
    reserved: set[str],
) -> PreparedJobTuple:
    job_id, job_dir = _allocate_job_dir(jobs_root, item, reserved)
    try:
        request, eff_params = _build_job_command_request(jobs_root, job_id, item, services)
        save_prepared_command_request(job_dir, request)
    except BaseException:
        shutil.rmtree(job_dir, ignore_errors=True)
        raise
    record: JSONRecord = {
        "job_id": job_id,
        "task_id": job_id,
        "status": "running",
        "state": "running",
        "code": None,
        "created_at": now_iso(),
        "finished_at": None,
        "evidence_dir": None,
        "run_path": None,
        "worker_pid": None,
        "worker_start_ticks": None,
        "forced_termination_reason": None,
    }
    return job_id, job_dir, record, eff_params


def _prepare_batch_jobs(
    jobs_root: Path,
    items: list[JSONRecord],
    services: ServiceRecordMap,
) -> JSONRecord:
    prepared: list[PreparedJobTuple] = []
    reserved: set[str] = set()
    try:
        for item in items:
            prepared.append(_prepare_single_standard_job(jobs_root, item, services, reserved))
    except BaseException:
        for _, job_dir, _, _ in prepared:
            shutil.rmtree(job_dir, ignore_errors=True)
        raise
    entries: list[JSONRecord] = []
    for job_id, job_dir, record, eff_params in prepared:
        write_atomic_json(job_dir / "job.json", record)
        entries.append({"job_id": job_id, "record": record, "params": eff_params})
    return {"batch": True, "jobs": entries}


def handle_job_prepare(req: JSONRecord) -> JSONRecord:
    """Validate job params, allocate job dir(s), and write initial job.json record(s)."""
    state_dir = Path(str(req["state_dir"]))
    params = req.get("params")
    if not isinstance(params, dict):
        raise ValueError("params must be an object")
    queued = bool(req.get("queued", False))
    jobs_root = state_dir / "jobs"
    jobs_root.mkdir(parents=True, exist_ok=True)
    action = str(params.get("action") or "start").strip().lower()
    if action == JOB_ACTION_CANDIDATE_RUN:
        spec = validate_candidate_run_params(params)
        job_id, job_dir = _allocate_job_dir(jobs_root, params, set())
        record = build_initial_candidate_record(job_id, spec, queued=queued)
        write_atomic_json(job_dir / "job.json", record)
        return {"batch": False, "jobs": [{"job_id": job_id, "record": record, "params": params}]}
    if action == JOB_ACTION_CONTEXT_SPEED:
        spec = validate_context_speed_params(params)
        job_id, job_dir = _allocate_job_dir(jobs_root, params, set())
        record = build_initial_speed_record(job_id, job_dir, spec, queued=queued)
        write_atomic_json(job_dir / "job.json", record)
        return {"batch": False, "jobs": [{"job_id": job_id, "record": record, "params": params}]}
    return _prepare_standard_or_batch(state_dir, jobs_root, action, params)


def _prepare_standard_or_batch(
    state_dir: Path, jobs_root: Path, action: str, params: JSONRecord
) -> JSONRecord:
    services = _live_service_records(state_dir)
    for list_key, item_key, allowed in (
        ("remote_run_paths", "from_run", action in ("resume", "rerun")),
        ("config_paths", "config_path", True),
    ):
        raw_list = params.get(list_key)
        if allowed and isinstance(raw_list, list):
            if not raw_list:
                raise ValueError(f"{list_key} must not be empty")
            base: JSONRecord = {k: v for k, v in params.items() if k not in (list_key, "job_id")}
            items: list[JSONRecord] = [{**base, item_key: p} for p in raw_list]
            return _prepare_batch_jobs(jobs_root, items, services)
    job_id, job_dir, record, eff_params = _prepare_single_standard_job(jobs_root, params, services, set())
    write_atomic_json(job_dir / "job.json", record)
    return {"batch": False, "jobs": [{"job_id": job_id, "record": record, "params": eff_params}]}


async def _run_standard_job(
    state_dir: Path,
    job_id: str,
    params: JSONRecord,
    record: JSONRecord,
    save_fn: Callable[[JSONRecord], None],
    event_fn: Callable[[str, JSONRecord], Awaitable[None]],
) -> None:
    from inferyard.application.execution import execute_async

    try:
        jobs_root = state_dir / "jobs"
        request = load_prepared_command_request(jobs_root / job_id)
        if request is None:
            request, _ = _build_job_command_request(
                jobs_root, job_id, params, _live_service_records(state_dir)
            )
        code, result = await execute_async(request)
        final_state = "done" if code == 0 else "cancelled" if code == 130 else "failed"
        set_status(record, final_state)
        record.update(
            code=code,
            finished_at=now_iso(),
            evidence_dir=result.evidence_dir,
            run_path=result.evidence_dir,
            run_id=result.run_id,
            result=asdict(result),
        )
    except asyncio.CancelledError:
        set_status(record, "cancelled")
        record.update(code=130, finished_at=now_iso())
    except (OSError, RuntimeError, ValueError, KeyError, TypeError, PreparationError) as exc:
        set_status(record, "failed")
        record.update(
            code=4,
            finished_at=now_iso(),
            error={"code": "job_failed", "message": str(exc) or type(exc).__name__, "limitations": []},
        )
    save_fn(record)
    await event_fn(EVENT_JOB_UPDATED, record)


async def _watch_cancel_marker(cancel_marker: Path, target: asyncio.Task[None]) -> None:
    while not target.done():
        if cancel_marker.exists():
            target.cancel()
            return
        await asyncio.sleep(0.1)


async def run_job_async(
    state_dir: Path,
    job_id: str,
    params: JSONRecord,
    *,
    emit_fn: Callable[[JSONRecord], None],
) -> None:
    """Execute one prepared benchmark job, stream events via emit_fn, and clean up temp services."""
    from inferyard.application.execution import execute_async

    job_dir = state_dir / "jobs" / job_id
    loaded_rec = read_json_dict(job_dir / "job.json")
    record: JSONRecord = dict(loaded_rec) if loaded_rec is not None else {"job_id": job_id, "task_id": job_id}

    def save_fn(rec: JSONRecord) -> None:
        write_atomic_json(job_dir / "job.json", rec)

    async def event_fn(name: str, payload: JSONRecord) -> None:
        emit_fn({"event": name, "data": dict(payload)})

    action = str(params.get("action") or "start").strip().lower()
    exec_lock = asyncio.Lock()
    supervisor: ServiceSupervisor | None = None
    try:
        if action == JOB_ACTION_CANDIDATE_RUN:
            supervisor = ServiceSupervisor(state_dir, event_sink=event_fn)
            spec = validate_candidate_run_params(params)
            coro = run_candidate_job(
                state_dir=state_dir, job_dir=job_dir, spec=spec, record=record,
                supervisor=supervisor, executor=execute_async, exec_lock=exec_lock,
                save_fn=save_fn, event_fn=event_fn,
            )
        elif action == JOB_ACTION_CONTEXT_SPEED:
            supervisor = ServiceSupervisor(state_dir, event_sink=event_fn)
            spec = validate_context_speed_params(params)
            coro = run_context_speed_job(
                job_dir=job_dir, spec=spec, record=record, supervisor=supervisor,
                executor=execute_async, exec_lock=exec_lock, save_fn=save_fn, event_fn=event_fn,
            )
        else:
            coro = _run_standard_job(state_dir, job_id, params, record, save_fn, event_fn)
        task = asyncio.create_task(coro)
        watcher = asyncio.create_task(_watch_cancel_marker(job_dir / CANCEL_MARKER_FILENAME, task))
        if os.name != "nt":
            loop = asyncio.get_running_loop()
            for sig in (signal.SIGINT, signal.SIGTERM):
                with suppress(NotImplementedError, ValueError):
                    loop.add_signal_handler(sig, task.cancel)
        try:
            await task
        finally:
            watcher.cancel()
            await asyncio.gather(watcher, return_exceptions=True)
    finally:
        if supervisor is not None:
            await supervisor.close()
