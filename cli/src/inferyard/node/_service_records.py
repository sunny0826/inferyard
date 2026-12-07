"""Service receipt persistence and initial service record construction helpers."""

from __future__ import annotations

from pathlib import Path

from inferyard.node._common import now_iso as _timestamp, set_status as _set_status, write_atomic_json


def save_receipt(root: Path, record: dict) -> None:
    write_atomic_json(root / record["service_id"] / "receipt.json", record)


def build_service_record(
    *, service_id: str, pid: int, start_ticks: int | None, port: int, log_path: Path,
    endpoint_url: str, plan: dict, params: dict, argv: list[str], lan_access: bool,
    gpu_layers, threads, extra_args: list[str], command_text: str, timeout_sec: float,
) -> dict:
    engine = plan.get("family") or params.get("engine") or params.get("engine_path") or ""
    engine_path = (
        params.get("installation") or params.get("runtime_receipt")
        or params.get("engine_path") or params.get("engine") or (argv[0] if argv else "")
    )
    req_port = params.get("port")
    record = {
        "service_id": service_id, "pid": pid, "start_ticks": start_ticks, "port": port,
        "requested_port": req_port if type(req_port) is int and req_port > 0 else 0,
        "log_path": str(log_path), "started_at": _timestamp(), "finished_at": None,
        "endpoint_url": endpoint_url, "endpoint": endpoint_url,
        "model": plan.get("model_path") or params.get("model_path") or params.get("model") or "",
        "model_name": str(params.get("model_name") or ""), "engine": engine,
        "engine_name": str(params.get("engine_name") or ""),
        "engine_path": str(engine_path) if engine_path else "",
        "family": plan.get("family") or engine, "adapter": plan.get("adapter"),
        "context_size": plan.get("context_size") or params.get("context_size"),
        "lan_access": lan_access, "gpu_layers": gpu_layers, "threads": threads,
        "extra_args": list(extra_args), "command": command_text, "ready_timeout": timeout_sec,
        "served_model": "", "memory_bytes": None, "exit_code": None, "crashed": False,
        "forced_termination_reason": None,
    }
    _set_status(record, "starting" if start_ticks is not None else "exited")
    return record
