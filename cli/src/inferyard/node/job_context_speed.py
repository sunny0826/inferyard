"""Remote context_speed (context-speed.v1) orchestration and result persistence."""

from __future__ import annotations

import asyncio
import json
import os
import platform
from dataclasses import asdict
from datetime import UTC, datetime
from pathlib import Path

from inferyard.application import community, device
from inferyard.application import context_speed as context_speed_app
from inferyard.application.types import CommandRequest
from inferyard.config.community_assets import libraries, model_template
from inferyard.config.community_candidates import resolve_max_tokens, selected_preflight
from inferyard.config.community_candidates_macos import build_config as build_community_config
from inferyard.config.context_speed_candidates import apply_recipe
from inferyard.config.context_speed_plan import experiment_for
from inferyard.config.loader import load_config
from inferyard.config.local_engines.inspection import describe as describe_candidate
from inferyard.config.toml_writer import render
from inferyard.contracts.context_speed_profile import BUNDLE_ID, CASES
from inferyard.contracts.node_protocol import CANCEL_MARKER_FILENAME, EVENT_JOB_UPDATED
from inferyard.contracts.validation import validate_document
from inferyard.node.diagnostics import ServiceStartupError, wait_temp_service_ready
from inferyard.node.linux_fallback_conditions import apply_linux_fallback_conditions
from inferyard.node.service_probe import (
    allocate_port,
    find_binary_runtime_receipt,
    resolve_engine_dir_binary,
)
from inferyard.platforms.identity import environment_snapshot, process_start_ticks
from inferyard.provisioning.preparation_io import (
    NewDirectory,
    asset_identity,
    base_details,
    finish,
    read_json,
    sha256,
    stat_identity,
)
from inferyard.provisioning.runtime_profiles import (
    LLAMA_SERVER_VERSION_PATTERN,
    RELEASE,
    resolve_llama_server_release,
)
from inferyard.provisioning.runtime_verification import query_version

SPEED_RESULT_FILENAME = "context_speed_result.json"
SPEED_POLL_INTERVAL = 0.2


def _now_iso() -> str:
    return datetime.now(UTC).isoformat()


def build_initial_speed_record(job_id: str, job_dir: Path, spec: dict, *, queued: bool) -> dict:
    return {
        "job_id": job_id,
        "task_id": job_id,
        "kind": "context_speed",
        "status": "starting",
        "state": "starting",
        "queued": queued,
        "preparation_stage": "preparing",
        "context_speed": {
            "display_model": spec["model_name"],
            "display_engine": spec["engine_name"],
            "completed": 0,
            "model": spec["model_path"],
            "engine": spec["engine_path"],
            "context": spec["context_size"],
            "stage": "preparing",
            "operations": str(job_dir / "ops"),
        },
        "code": None,
        "created_at": _now_iso(),
        "started_at": None,
        "finished_at": None,
        "evidence_dir": None,
        "run_path": None,
    }


def _write_atomic_json(path: Path, value: dict) -> None:
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_text(json.dumps(value, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    os.replace(tmp, path)


def _is_installation_engine(params: dict, engine_raw: str) -> bool:
    if params.get("installation"):
        return True
    p = Path(engine_raw)
    if p.name == "installation.json":
        return True
    return p.is_dir() and (p / "installation.json").is_file()


def validate_context_speed_params(params: dict) -> dict:
    model_raw = params.get("model_path") or params.get("model")
    engine_raw = (
        params.get("engine_path") or params.get("engine") or params.get("runtime_receipt") or ""
    )
    if not isinstance(model_raw, str) or not model_raw.strip():
        raise ValueError("model_path is required")
    if _is_installation_engine(params, str(engine_raw)):
        raise ValueError("local_engine_context_speed_unsupported")
    if not isinstance(engine_raw, str) or not engine_raw.strip():
        raise ValueError("engine_path is required")

    ctx = params.get("context_size") if params.get("context_size") is not None else params.get("context")
    if type(ctx) is not int or ctx not in CASES:
        raise ValueError("context_unsupported")

    return {
        "model_path": model_raw.strip(),
        "model_name": str(params.get("model_name") or Path(model_raw.strip()).stem),
        "engine_path": engine_raw.strip(),
        "engine_name": str(params.get("engine_name") or Path(engine_raw.strip()).name),
        "runtime_receipt": (
            str(params["runtime_receipt"]).strip() if params.get("runtime_receipt") else None
        ),
        "context_size": ctx,
    }


def _resolve_binary_or_receipt(spec: dict) -> tuple[Path | None, Path | None]:
    explicit_rec = spec["runtime_receipt"]
    if explicit_rec:
        rec = Path(explicit_rec)
        return None, rec
    eng = Path(spec["engine_path"])
    if eng.name == "runtime-receipt.json" and eng.is_file():
        return None, eng
    if eng.is_dir():
        if (eng / "runtime-receipt.json").is_file():
            return None, eng / "runtime-receipt.json"
        resolved = resolve_engine_dir_binary(eng)
        if resolved is None:
            raise RuntimeError("engine_binary_not_found")
        if (found_rec := find_binary_runtime_receipt(resolved)) is not None:
            return resolved, found_rec
        return resolved, None
    if eng.is_file():
        if (found_rec := find_binary_runtime_receipt(eng)) is not None:
            return eng.resolve(strict=True), found_rec
        return eng.resolve(strict=True), None
    raise RuntimeError("engine_binary_not_found")


def _create_fallback_prism_candidate(
    *,
    ops_dir: Path,
    preflight_json: Path,
    bundle_json: Path,
    results_dir: Path,
    cand_dir: Path,
    engine_bin: Path,
    context_size: int,
    port: int,
) -> Path:
    system = platform.system()
    selected = selected_preflight(preflight_json, system)
    bundle = read_json(bundle_json)
    engine_id = asset_identity(engine_bin.resolve(strict=True))
    model_id = stat_identity(Path(selected["model_path"]))
    metadata, template_raw = model_template(model_id.path)
    patterns = ("*.dylib",) if system == "Darwin" else ("*.dll",) if system == "Windows" else ("*.so*",)
    lib_map = libraries(Path(engine_id.path), patterns)
    try:
        ver_out = query_version(Path(engine_id.path), LLAMA_SERVER_VERSION_PATTERN)
        release = resolve_llama_server_release(ver_out)
    except Exception:
        release = RELEASE
    manifest_path = cand_dir / "engine-sha256.json"
    template_path = cand_dir / "chat-template.jinja"
    max_tokens = resolve_max_tokens(bundle, selected["context_size"], reasoning_mode="off")
    env_snap = environment_snapshot()
    config = build_community_config(
        selected,
        model_id,
        metadata,
        template_raw.decode(),
        template_path,
        manifest_path,
        engine_id,
        release,
        bundle_json.resolve(),
        bundle["version"],
        results_dir.resolve(),
        env_snap,
        repo="local",
        revision=None,
        port=port,
        max_tokens=max_tokens,
        reasoning_mode="off",
    )
    if system == "Linux":
        config["device"]["id"] = "LAB-LINUX-001"
        apply_linux_fallback_conditions(config, env_snap)
    elif system == "Windows":
        config["device"]["id"] = "LAB-WINDOWS-001"
    apply_recipe(config, metadata, context_size)
    experiment_for(config, bundle)
    validate_document("config", config)
    content = render(config)
    output = NewDirectory(cand_dir, (preflight_json, bundle_json, Path(engine_id.path), Path(model_id.path)))
    output.write("chat-template.jinja", template_raw)
    if asset_identity(template_path).sha256 != sha256(template_raw):
        raise RuntimeError("serialization_mismatch")
    output.json("engine-sha256.json", lib_map)
    candidate = output.write("candidate.toml", content.encode())
    finish(output, "preparation.json", "config_candidate.v1", {**base_details(output.path), "candidate": str(candidate)})
    return candidate


def _prepare_speed_candidate_sync(spec: dict, ops_dir: Path, batch_dir: Path) -> tuple[Path, int]:
    code, res = community.execute(CommandRequest("init", community_bundle=BUNDLE_ID, out=ops_dir))
    if code != 0:
        raise RuntimeError(res.limitations[0] if res.limitations else "workspace_init_failed")

    preflight_dir = ops_dir / "preflight" / "selected"
    d_code, d_res = device.execute(
        CommandRequest("device-check", model_path=Path(spec["model_path"]), out=preflight_dir)
    )
    if d_code != 0:
        raise RuntimeError(d_res.limitations[0] if d_res.limitations else "device_preflight_blocked")
    preflight_json = preflight_dir / "device-preflight.json"

    port = allocate_port()
    cand_dir = ops_dir / "candidates" / "selected"
    engine_bin, receipt = _resolve_binary_or_receipt(spec)
    system = platform.system()

    if system == "Windows" and receipt is not None:
        c_code, c_res = community.execute(
            CommandRequest(
                "config create",
                workspace=ops_dir,
                bundle_path=Path(BUNDLE_ID),
                benchmark_profile="context-speed",
                context_size=spec["context_size"],
                preflight=preflight_json,
                output_root=batch_dir,
                port=port,
                runtime_receipt=receipt,
                out=cand_dir,
            )
        )
        if c_code == 0:
            return cand_dir / "candidate.toml", port
        if engine_bin is None:
            raise RuntimeError(c_res.limitations[0] if c_res.limitations else "candidate_create_failed")
    elif system == "Darwin" and engine_bin is not None and receipt is None:
        c_code, c_res = community.execute(
            CommandRequest(
                "config create",
                workspace=ops_dir,
                bundle_path=Path(BUNDLE_ID),
                benchmark_profile="context-speed",
                context_size=spec["context_size"],
                preflight=preflight_json,
                output_root=batch_dir,
                port=port,
                engine_path=engine_bin,
                out=cand_dir,
            )
        )
        if c_code == 0:
            return cand_dir / "candidate.toml", port

    if engine_bin is None:
        raise RuntimeError("engine_binary_not_found")
    candidate = _create_fallback_prism_candidate(
        ops_dir=ops_dir,
        preflight_json=preflight_json,
        bundle_json=ops_dir / "bundles" / f"{BUNDLE_ID}.json",
        results_dir=batch_dir,
        cand_dir=cand_dir,
        engine_bin=engine_bin,
        context_size=spec["context_size"],
        port=port,
    )
    return candidate, port


def _build_speed_service_plan(candidate_toml: Path) -> dict:
    desc = describe_candidate(CommandRequest("config describe", candidate=candidate_toml))
    launch = desc["launch"]
    return {
        "argv": list(launch["argv"]),
        "working_directory": launch.get("working_directory"),
        "environment": dict(launch.get("environment") or {}),
        "endpoint": desc["endpoint"]["url"],
        "family": desc.get("family") or "llama-cpp",
        "adapter": desc.get("adapter") or "prism_llama_server_v1",
        "model_path": desc["assets"]["model"]["path"],
        "context_size": desc["conditions"]["context_size"],
    }


def _bind_and_plan_speed_sync(
    candidate_toml: Path, ops_dir: Path, server_pid: int, endpoint_url: str
) -> Path:
    bound_dir = ops_dir / "bound" / "selected"
    b_code, b_res = community.execute(
        CommandRequest(
            "config bind",
            candidate=candidate_toml,
            server_pid=server_pid,
            endpoint_url=endpoint_url,
            out=bound_dir,
        )
    )
    if b_code != 0:
        raise RuntimeError(b_res.limitations[0] if b_res.limitations else "candidate_bind_failed")
    loaded = load_config(bound_dir / "config.toml")
    plan_dir = ops_dir / "plans" / "selected"
    p_code, p_res = context_speed_app.execute(
        CommandRequest("plan", preset="context-speed", config=loaded, out=plan_dir)
    )
    if p_code != 0:
        raise RuntimeError(p_res.limitations[0] if p_res.limitations else "speed_plan_failed")
    return plan_dir / "plan.json"


def _count_sealed_speed_trials(batch_dir: Path) -> int:
    runs_dir = batch_dir / "runs"
    if not runs_dir.is_dir():
        return 0
    return sum(1 for p in runs_dir.iterdir() if p.is_dir() and (p / "manifest.json").is_file())


async def run_context_speed_job(
    *,
    job_dir: Path,
    spec: dict,
    record: dict,
    supervisor,
    executor,
    exec_lock: asyncio.Lock,
    save_fn,
    event_fn,
) -> None:
    ops_dir = job_dir / "ops"
    batch_dir = job_dir / "results" / "context-speed-batch"
    cancel_marker = job_dir / CANCEL_MARKER_FILENAME
    temp_service_id: str | None = None

    async def set_speed_stage(stage: str, *, state: str | None = None, completed: int | None = None) -> None:
        speed_info = dict(record.get("context_speed") or {})
        speed_info["stage"] = stage
        if completed is not None:
            speed_info["completed"] = completed
        record["context_speed"] = speed_info
        record["preparation_stage"] = "" if stage in ("measuring", "done") else stage
        if state is not None:
            record["state"] = state
            record["status"] = state
        save_fn(record)
        await event_fn(EVENT_JOB_UPDATED, dict(record))

    try:
        async with exec_lock:
            record["started_at"] = record.get("started_at") or _now_iso()
            record["queued"] = False
            await set_speed_stage("preparing", state="starting", completed=0)

            candidate_toml, port = await asyncio.to_thread(
                _prepare_speed_candidate_sync, spec, ops_dir, batch_dir
            )

            await set_speed_stage("binding")
            plan = await asyncio.to_thread(_build_speed_service_plan, candidate_toml)
            started = await supervisor.start(
                {
                    "plan": plan,
                    "port": port,
                    "model_name": spec["model_name"],
                    "engine_name": spec["engine_name"],
                }
            )
            temp_service_id = started["service_id"]
            await wait_temp_service_ready(supervisor, temp_service_id, cancel_marker)

            ep = supervisor.endpoint(temp_service_id)
            if process_start_ticks(ep["server_pid"]) != ep["process_start_ticks"]:
                raise RuntimeError("service_identity_changed")

            await set_speed_stage("planning")
            plan_json = await asyncio.to_thread(
                _bind_and_plan_speed_sync,
                candidate_toml,
                ops_dir,
                int(ep["server_pid"]),
                str(ep["url"]),
            )

            await set_speed_stage("measuring", state="running", completed=0)
            stop_poll = asyncio.Event()
            last_completed = 0

            async def _poll_trials(stop_ev: asyncio.Event = stop_poll) -> None:
                nonlocal last_completed
                while not stop_ev.is_set():
                    count = await asyncio.to_thread(_count_sealed_speed_trials, batch_dir)
                    if count > last_completed:
                        last_completed = min(count, 5)
                        await set_speed_stage("measuring", completed=last_completed)
                    try:
                        await asyncio.wait_for(stop_ev.wait(), timeout=SPEED_POLL_INTERVAL)
                    except TimeoutError:
                        continue

            poll_task = asyncio.create_task(_poll_trials())
            try:
                code, result = await executor(
                    CommandRequest("run", frozen_plan=plan_json, output_root=batch_dir)
                )
            finally:
                stop_poll.set()
                await asyncio.gather(poll_task, return_exceptions=True)

            record["code"] = code
            record["evidence_dir"] = str(batch_dir)
            record["run_path"] = str(batch_dir)
            record["result"] = asdict(result)

            await set_speed_stage("reading")
            s_code, s_res = await asyncio.to_thread(
                context_speed_app.execute, CommandRequest("speed-results", batch=batch_dir)
            )
            details = s_res.details if isinstance(s_res.details, dict) else None
            if details is not None and details.get("read_state") == "readable":
                _write_atomic_json(job_dir / SPEED_RESULT_FILENAME, details)
                samples = details.get("samples")
                done_count = len(samples) if isinstance(samples, list) else last_completed
            else:
                done_count = last_completed

            if code == 0 and s_code == 0:
                record["finished_at"] = _now_iso()
                await set_speed_stage("done", state="done", completed=done_count)
                return

            if code == 130 or cancel_marker.exists():
                record["finished_at"] = _now_iso()
                await set_speed_stage("cancelled", state="cancelled", completed=done_count)
                return

            err_code = "context_speed_failed"
            if code != 0 and result.limitations:
                err_code = str(result.limitations[0])
            elif details and isinstance(details.get("error"), dict):
                err_code = str(details["error"].get("code") or err_code)
            elif result.limitations:
                err_code = str(result.limitations[0])
            record["error"] = {"code": err_code, "message": err_code, "limitations": [err_code]}
            record["finished_at"] = _now_iso()
            await set_speed_stage("failed", state="failed", completed=done_count)
    except asyncio.CancelledError:
        record.update(state="cancelled", status="cancelled", code=130, finished_at=_now_iso())
        if isinstance(record.get("context_speed"), dict):
            record["context_speed"] = {**record["context_speed"], "stage": "cancelled"}
        save_fn(record)
        await event_fn(EVENT_JOB_UPDATED, dict(record))
    except Exception as exc:
        err = (
            exc.as_error_dict()
            if isinstance(exc, ServiceStartupError)
            else {
                "code": (msg := str(exc) or type(exc).__name__),
                "message": msg,
                "limitations": [msg],
            }
        )
        record.update(state="failed", status="failed", code=4, finished_at=_now_iso(), error=err)
        if isinstance(record.get("context_speed"), dict):
            record["context_speed"] = {**record["context_speed"], "stage": "failed"}
        save_fn(record)
        await event_fn(EVENT_JOB_UPDATED, dict(record))
    finally:
        if temp_service_id is not None:
            svc_state = (supervisor.services.get(temp_service_id) or {}).get("status")
            if svc_state not in ("exited", "stopped"):
                try:
                    await supervisor.stop(temp_service_id)
                except Exception:
                    pass
