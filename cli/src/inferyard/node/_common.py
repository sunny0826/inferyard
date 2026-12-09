"""Shared IO, timestamp, symlink-guard, and temp-service lifecycle helpers for node modules."""

from __future__ import annotations

import asyncio
import os
import sys
from collections.abc import Mapping
from pathlib import Path
from typing import TYPE_CHECKING, Protocol

from inferyard._io import atomic_write_json, now_iso as now_iso, read_json_dict as read_json_dict
from inferyard.provisioning.preparation_io import linked

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

SAFE_ID_CHARS = frozenset("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-")


class RPCError(RuntimeError):
    def __init__(self, code: str, message: str, details: JSONRecord | None = None) -> None:
        super().__init__(message)
        self.code, self.message, self.details = code, message, details

    def as_dict(self) -> JSONRecord:
        out: JSONRecord = {"code": self.code, "message": self.message}
        if self.details:
            out["details"] = self.details
        return out


def set_status(record: dict, status: str) -> None:
    record["state"] = record["status"] = status


def write_atomic_json(path: Path, value: dict, *, ensure_ascii: bool = True) -> None:
    atomic_write_json(path, value, ensure_ascii=ensure_ascii, mode=None, sync_parent=False)


def check_no_symlink_ancestors(target: Path, root: Path, error_msg: str) -> None:
    if linked(root):
        raise ValueError(error_msg)
    for parent in target.parents:
        if not parent.is_relative_to(root):
            break
        if os.path.lexists(parent) and linked(parent):
            raise ValueError(error_msg)
    if os.path.lexists(target) and linked(target):
        raise ValueError(error_msg)


def build_initial_job_record(job_id: str, kind: str, *, queued: bool, extra: dict) -> dict:
    return {
        "job_id": job_id, "task_id": job_id, "kind": kind, "status": "starting",
        "state": "starting", "queued": queued, "preparation_stage": "preparing", **extra,
        "code": None, "created_at": now_iso(), "started_at": None, "finished_at": None,
        "evidence_dir": None, "run_path": None,
    }


def build_temp_service_plan(
    candidate_toml: Path, *, default_family: str | None = None,
    default_adapter: str = "local_openai_v1",
) -> dict:
    from inferyard.application.types import CommandRequest
    from inferyard.config.local_engines.binding import describe as describe_candidate

    desc = describe_candidate(CommandRequest("config describe", candidate=candidate_toml))
    launch = desc["launch"]
    return {
        "argv": list(launch["argv"]), "working_directory": launch.get("working_directory"),
        "environment": dict(launch.get("environment") or {}), "endpoint": desc["endpoint"]["url"],
        "family": desc.get("family") or default_family if default_family else desc["family"],
        "adapter": desc.get("adapter") or default_adapter,
        "model_path": desc["assets"]["model"]["path"],
        "context_size": desc["conditions"]["context_size"],
    }


def verify_service_identity(ep: dict, *, ticks_fn=None) -> None:
    if ticks_fn is None:
        from inferyard.platforms.identity import process_start_ticks as ticks_fn

    if ticks_fn(ep["server_pid"]) != ep["process_start_ticks"]:
        raise RuntimeError("service_identity_changed")


async def start_temp_service(
    supervisor, plan: dict, port: int, spec: dict, cancel_marker: Path, *, wait_fn=None
) -> tuple[str, dict]:
    if wait_fn is None:
        from inferyard.node.diagnostics import wait_temp_service_ready as wait_fn

    started = await supervisor.start(
        {
            "plan": plan, "port": port, "model_name": spec["model_name"],
            "engine_name": spec["engine_name"],
        }
    )
    service_id = started["service_id"]
    try:
        await wait_fn(supervisor, service_id, cancel_marker)
        return service_id, supervisor.endpoint(service_id)
    except BaseException:
        await stop_temp_service(supervisor, service_id)
        raise


class _StoppableSupervisor(Protocol):
    services: Mapping[str, Mapping[str, str | int | float | bool | None]]

    async def stop(self, service_id: str) -> Mapping[str, str | int | float | bool | None]: ...


class _StopErrorRecord(Protocol):
    def __setitem__(self, key: str, value: str) -> None: ...


async def stop_temp_service(
    supervisor: _StoppableSupervisor,
    service_id: str | None,
    *,
    record: _StopErrorRecord | None = None,
) -> str | None:
    if service_id is None:
        return None
    svc_state = (supervisor.services.get(service_id) or {}).get("status")
    if svc_state in ("exited", "stopped"):
        return None
    stop_task = asyncio.ensure_future(supervisor.stop(service_id))
    while not stop_task.done():
        try:
            await asyncio.wait({stop_task})
        except asyncio.CancelledError:
            continue
    reason: str | None = None
    if stop_task.cancelled():
        reason = "service_stop_cancelled"
    elif (exc := stop_task.exception()) is not None:
        reason = str(exc) or type(exc).__name__
    if reason is not None:
        print(f"node job: failed to stop temp service {service_id}: {reason}", file=sys.stderr)
        if record is not None:
            record["temp_service_stop_error"] = reason
    return reason


def format_job_error(exc: Exception) -> dict:
    from inferyard.node.diagnostics import ServiceStartupError

    if isinstance(exc, ServiceStartupError):
        return exc.as_error_dict()
    msg = str(exc) or type(exc).__name__
    return {"code": msg, "message": msg, "limitations": [msg]}


async def run_polling_task(stop_ev: asyncio.Event, interval: float, tick_fn) -> None:
    while not stop_ev.is_set():
        await tick_fn()
        try:
            await asyncio.wait_for(stop_ev.wait(), timeout=interval)
        except TimeoutError:
            continue


def bind_candidate_sync(
    candidate_toml: Path, server_pid: int, endpoint_url: str, bound_dir: Path, *, execute_fn,
) -> Path:
    from inferyard.application.types import CommandRequest

    code, res = execute_fn(
        CommandRequest(
            "config bind", candidate=candidate_toml, server_pid=server_pid,
            endpoint_url=endpoint_url, out=bound_dir,
        )
    )
    if code != 0:
        raise RuntimeError(res.limitations[0] if res.limitations else "candidate_bind_failed")
    return bound_dir / "config.toml"
