"""Receipt persistence and status helpers for ServiceSupervisor."""

from __future__ import annotations

import json
import os
from datetime import UTC, datetime
from pathlib import Path


def timestamp() -> str:
    return datetime.now(UTC).isoformat()


def set_status(record: dict, status: str) -> None:
    record["state"] = status
    record["status"] = status


def save_receipt(root: Path, record: dict) -> None:
    path = root / record["service_id"] / "receipt.json"
    temporary = path.with_suffix(".tmp")
    temporary.write_text(json.dumps(record, indent=2) + "\n", encoding="utf-8")
    os.replace(temporary, path)


def load_saved_receipts(root: Path, process_matches_fn, mark_exited_fn) -> dict[str, dict]:
    services: dict[str, dict] = {}
    for path in root.glob("*/receipt.json"):
        try:
            record = json.loads(path.read_text(encoding="utf-8"))
            if not isinstance(record.get("service_id"), str):
                continue
            record.setdefault("state", record.get("status"))
            if record.get("status") == "stopping" and not process_matches_fn(record):
                set_status(record, "stopped")
                record.update(crashed=False, finished_at=record.get("finished_at") or timestamp())
                save_receipt(root, record)
            elif record.get("status") in ("starting", "running") and not process_matches_fn(record):
                mark_exited_fn(record)
            services[record["service_id"]] = record
        except (OSError, ValueError):
            continue
    return services


def build_service_record(
    *,
    service_id: str,
    pid: int,
    start_ticks: int | None,
    port: int,
    log_path: Path,
    endpoint_url: str,
    plan: dict,
    params: dict,
    argv: list[str],
    lan_access: bool,
    gpu_layers,
    threads,
    extra_args: list[str],
    command_text: str,
    timeout_sec: float,
) -> dict:
    engine = plan.get("family") or params.get("engine") or params.get("engine_path") or ""
    engine_path = (
        params.get("installation")
        or params.get("runtime_receipt")
        or params.get("engine_path")
        or params.get("engine")
        or (argv[0] if argv else "")
    )
    model_val = plan.get("model_path") or params.get("model_path") or params.get("model") or ""
    req_port = params.get("port")
    record = {
        "service_id": service_id,
        "pid": pid,
        "start_ticks": start_ticks,
        "port": port,
        "requested_port": req_port if type(req_port) is int and req_port > 0 else 0,
        "log_path": str(log_path),
        "started_at": timestamp(),
        "finished_at": None,
        "endpoint_url": endpoint_url,
        "endpoint": endpoint_url,
        "model": model_val,
        "model_name": str(params.get("model_name") or ""),
        "engine": engine,
        "engine_name": str(params.get("engine_name") or ""),
        "engine_path": str(engine_path) if engine_path else "",
        "family": plan.get("family") or engine,
        "adapter": plan.get("adapter"),
        "context_size": plan.get("context_size") or params.get("context_size"),
        "lan_access": lan_access,
        "gpu_layers": gpu_layers,
        "threads": threads,
        "extra_args": list(extra_args),
        "command": command_text,
        "ready_timeout": timeout_sec,
        "served_model": "",
        "memory_bytes": None,
        "exit_code": None,
        "crashed": False,
        "forced_termination_reason": None,
    }
    set_status(record, "starting" if start_ticks is not None else "exited")
    return record
