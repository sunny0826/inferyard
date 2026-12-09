"""Stateless short-lived Python worker entrypoints invoked by Go inferyardd."""

from __future__ import annotations

import asyncio
import json
import sys
from pathlib import Path
from typing import TYPE_CHECKING
from urllib.parse import urlsplit

from inferyard.contracts.redaction import sanitize_text
from inferyard.node._common import read_json_dict
from inferyard.node.report_export import export_report
from inferyard.node.rpc import RPCError
from inferyard.node.rpc_job_worker import handle_job_prepare, run_job_async
from inferyard.node.service_probe import (
    apply_service_params,
    display_command,
    prepare_service_plan,
    sanitize_extra_args,
)
from inferyard.provisioning.preparation_io import PreparationError

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

RPC_FRAME_PREFIX = "\x1eINFERYARD_RPC:"
JOB_EVENT_PREFIX = "\x1eINFERYARD_JOB:"


def emit_frame(prefix: str, payload: JSONRecord) -> None:
    line = json.dumps(payload, separators=(",", ":"), ensure_ascii=False)
    sys.stdout.write(f"{prefix}{line}\n")
    sys.stdout.flush()


def _error_payload(exc: BaseException) -> JSONRecord:
    if isinstance(exc, RPCError):
        return dict(exc.as_dict())
    if isinstance(exc, PreparationError):
        out: JSONRecord = {"code": exc.reason, "message": exc.reason}
        if exc.details:
            out["details"] = exc.details
        return out
    if isinstance(exc, (KeyError, TypeError, ValueError)):
        msg = sanitize_text(str(exc), limit=512, single_line=True) or "invalid RPC parameters"
        return {"code": "invalid_params", "message": msg}
    msg = sanitize_text(str(exc), limit=512, single_line=True) or type(exc).__name__
    return {"code": "operation_failed", "message": msg}


def _read_stdin_payload() -> JSONRecord:
    raw = json.loads(sys.stdin.read() or "{}")
    if not isinstance(raw, dict):
        raise ValueError("worker input must be a JSON object")
    return raw


def _validate_plan_argv(plan: JSONRecord, port: int) -> list[str]:
    argv = plan.get("argv")
    if not isinstance(argv, list) or not argv or any(not isinstance(x, str) for x in argv):
        raise ValueError("serve plan has invalid argv")
    if urlsplit(str(plan.get("endpoint") or "")).port not in (None, port):
        raise ValueError("serve plan port mismatch")
    return [x for x in argv if isinstance(x, str)]


def _first_non_empty(*values: JSONValue) -> str:
    for val in values:
        if val:
            return str(val)
    return ""


def _build_service_plan_response(
    plan: JSONRecord,
    params: JSONRecord,
    argv: list[str],
    endpoint_url: str,
    extra_args: list[str],
) -> JSONRecord:
    engine = _first_non_empty(plan.get("family"), params.get("engine"), params.get("engine_path"))
    engine_path = _first_non_empty(
        params.get("installation"),
        params.get("runtime_receipt"),
        params.get("engine_path"),
        params.get("engine"),
        argv[0],
    )
    model_path = _first_non_empty(plan.get("model_path"), params.get("model_path"), params.get("model"))
    raw_env = plan.get("environment")
    env_dict = dict(raw_env) if isinstance(raw_env, dict) else {}
    ctx = plan.get("context_size") if plan.get("context_size") is not None else params.get("context_size")
    return {
        "argv": argv,
        "endpoint_url": endpoint_url,
        "working_directory": _first_non_empty(plan.get("working_directory")),
        "environment": env_dict,
        "family": _first_non_empty(plan.get("family"), engine),
        "adapter": _first_non_empty(plan.get("adapter")),
        "model_path": model_path,
        "context_size": ctx,
        "extra_args": list(extra_args),
        "command": display_command(argv),
        "engine": engine,
        "engine_path": engine_path,
    }


def _handle_service_plan(req: JSONRecord) -> JSONRecord:
    params = req.get("params")
    if not isinstance(params, dict):
        raise ValueError("params must be an object")
    service_dir = Path(str(req["service_dir"]))
    raw_port = req["port"]
    if not isinstance(raw_port, int):
        raise ValueError("invalid service port")
    port = raw_port
    lan_access = bool(params.get("lan_access", False))
    extra_args = sanitize_extra_args(params.get("extra_args"), lan_access=lan_access)
    plan = prepare_service_plan(params, service_dir, port)
    raw_argv = _validate_plan_argv(plan, port)
    family = _first_non_empty(plan.get("family"), params.get("engine_family"))
    gpu_raw, thr_raw = params.get("gpu_layers"), params.get("threads")
    argv, endpoint_url = apply_service_params(
        raw_argv,
        family=family,
        lan_access=lan_access,
        gpu_layers=gpu_raw if isinstance(gpu_raw, int) else None,
        threads=thr_raw if isinstance(thr_raw, int) else None,
        extra_args=extra_args,
        port=port,
        service_dir=service_dir,
    )
    return _build_service_plan_response(plan, params, argv, endpoint_url, extra_args)


def _overlay_report_provenance(exported: JSONRecord, report_path: str) -> None:
    prov = read_json_dict(Path(report_path) / "provenance.json")
    if not prov:
        return
    src_paths = exported.get("remote_run_paths")
    if (
        prov.get("verified_from_raw")
        and isinstance(src_paths, list)
        and src_paths
        and all(isinstance(p, str) and Path(p).is_dir() for p in src_paths)
    ):
        exported.update(verified_from_raw=True, verification="raw_evidence")
    exclusivity = prov.get("exclusivity")
    if isinstance(exclusivity, str) and exclusivity:
        exported["exclusivity"] = exclusivity


def _handle_report_export(req: JSONRecord) -> JSONRecord:
    state_dir = Path(str(req["state_dir"]))
    workspace = Path(str(req["workspace"]))
    raw_run_path = req.get("run_path")
    raw_run_paths = req.get("run_paths")
    raw_report_path = req.get("report_path")
    raw_out = req.get("out")
    from_job_records = bool(req.get("from_job_records", False))
    exported: JSONRecord = export_report(
        state_dir=state_dir,
        run_path=raw_run_path if isinstance(raw_run_path, str) else None,
        run_paths=[str(p) for p in raw_run_paths] if isinstance(raw_run_paths, list) else None,
        report_path=raw_report_path if isinstance(raw_report_path, str) else None,
        out=raw_out if isinstance(raw_out, str) else None,
        allowed_input_roots=None if from_job_records else (state_dir, workspace),
        allowed_output_roots=(state_dir / "reports", workspace / "reports"),
    )
    if isinstance(raw_report_path, str) and raw_report_path and raw_out is None:
        _overlay_report_provenance(exported, raw_report_path)
    return exported


def _dispatch_oneshot(action: str, req: JSONRecord) -> JSONRecord:
    if action == "service-plan":
        return _handle_service_plan(req)
    if action == "report-export":
        return _handle_report_export(req)
    if action == "job-prepare":
        return handle_job_prepare(req)
    raise ValueError(f"unknown worker action: {action}")


def main(argv: list[str] | None = None) -> int:
    args = sys.argv[1:] if argv is None else argv
    if len(args) != 1:
        emit_frame(
            RPC_FRAME_PREFIX,
            {"ok": False, "error": {"code": "invalid_params", "message": "worker action required"}},
        )
        return 1
    action = args[0]
    if action == "job-run":
        req = _read_stdin_payload()
        raw_params = req.get("params")
        job_params: JSONRecord = dict(raw_params) if isinstance(raw_params, dict) else {}
        asyncio.run(
            run_job_async(
                Path(str(req["state_dir"])),
                str(req["job_id"]),
                job_params,
                emit_fn=lambda payload: emit_frame(JOB_EVENT_PREFIX, payload),
            )
        )
        return 0
    try:
        result = _dispatch_oneshot(action, _read_stdin_payload())
    except (RPCError, PreparationError, KeyError, TypeError, ValueError, OSError, RuntimeError) as exc:
        emit_frame(RPC_FRAME_PREFIX, {"ok": False, "error": _error_payload(exc)})
        return 0
    emit_frame(RPC_FRAME_PREFIX, {"ok": True, "result": result})
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
