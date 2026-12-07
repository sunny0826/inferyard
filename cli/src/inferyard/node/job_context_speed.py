"""Remote context_speed (context-speed.v1) orchestration and result persistence."""

from __future__ import annotations

import asyncio
import platform
import subprocess
from contextlib import suppress
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import TypedDict

from inferyard.application import device, context_speed as context_speed_app
from inferyard.application.preparation import execute_community
from inferyard.application.types import CommandRequest
from inferyard.config.community_workspace import libraries, model_template
from inferyard.config.community_candidates import (
    PlatformCandidateInputs, apply_recipe, build_macos_config, resolve_max_tokens, selected_preflight,
)
from inferyard.config.context_speed_plan import experiment_for
from inferyard.config.loader import load_config
from inferyard.config.toml_writer import render
from inferyard.contracts.context_speed_profile import BUNDLE_ID, CASES
from inferyard.contracts.node_protocol import CANCEL_MARKER_FILENAME, EVENT_JOB_UPDATED
from inferyard.contracts.validation import validate_document
from inferyard.node._common import (
    bind_candidate_sync, build_initial_job_record, build_temp_service_plan, format_job_error,
    now_iso, run_polling_task, set_status, start_temp_service, stop_temp_service,
    verify_service_identity, write_atomic_json,
)
from inferyard.node.diagnostics import wait_temp_service_ready
from inferyard.node.service_probe import (
    allocate_port, find_binary_runtime_receipt, resolve_engine_dir_binary,
)
from inferyard.platforms.identity import environment_snapshot, process_start_ticks
from inferyard.provisioning.preparation_io import (
    NewDirectory, PreparationError, asset_identity, base_details, finish, read_json, sha256, stat_identity,
)
from inferyard.provisioning.runtime_profiles import (
    LLAMA_SERVER_VERSION_PATTERN, RELEASE, resolve_llama_server_release,
)
from inferyard.provisioning.runtime_verification import query_version

SPEED_RESULT_FILENAME = "context_speed_result.json"
SPEED_POLL_INTERVAL = 0.2
_UNOBSERVABLE_ADMISSION = {"definition": "environment-admission.v2", "required_fields": []}


def build_initial_speed_record(job_id: str, job_dir: Path, spec: dict, *, queued: bool) -> dict:
    return build_initial_job_record(
        job_id,
        "context_speed",
        queued=queued,
        extra={
            "context_speed": {
                "display_model": spec["model_name"], "display_engine": spec["engine_name"],
                "completed": 0, "model": spec["model_path"], "engine": spec["engine_path"],
                "context": spec["context_size"], "stage": "preparing",
                "operations": str(job_dir / "ops"),
            }
        },
    )


def _apply_linux_fallback_conditions(config: dict, env_snap: dict) -> None:
    conditions = config["conditions"]
    ac_online = env_snap.get("ac_online") if type(env_snap.get("ac_online")) is bool else None
    obs = {k: v for k in ("profile", "governor") if isinstance(v := env_snap.get(k), str) and v.strip()}
    conditions["ac_online"] = ac_online if ac_online is not None else True
    conditions.update(obs)
    if ac_online is None or len(obs) != 2:
        conditions["environment_admission"] = dict(_UNOBSERVABLE_ADMISSION)
    epp = env_snap.get("epp")
    has_epp = isinstance(epp, str) and bool(epp.strip())
    conditions["epp"], conditions["require_epp_match"] = (epp, True) if has_epp else ("unknown", False)


def _is_installation_engine(params: dict, engine_raw: str) -> bool:
    if params.get("installation"):
        return True
    p = Path(engine_raw)
    return p.name == "installation.json" or (p.is_dir() and (p / "installation.json").is_file())


def validate_context_speed_params(params: dict) -> dict:
    model_raw = params.get("model_path") or params.get("model")
    engine_raw = params.get("engine_path") or params.get("engine") or params.get("runtime_receipt") or ""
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
        "runtime_receipt": str(params["runtime_receipt"]).strip() if params.get("runtime_receipt") else None,
        "context_size": ctx,
    }


def _resolve_binary_or_receipt(spec: dict) -> tuple[Path | None, Path | None]:
    if spec["runtime_receipt"]:
        return None, Path(spec["runtime_receipt"])
    eng = Path(spec["engine_path"])
    if eng.name == "runtime-receipt.json" and eng.is_file():
        return None, eng
    if eng.is_dir():
        if (eng / "runtime-receipt.json").is_file():
            return None, eng / "runtime-receipt.json"
        if (resolved := resolve_engine_dir_binary(eng)) is None:
            raise RuntimeError("engine_binary_not_found")
        return resolved, find_binary_runtime_receipt(resolved)
    if eng.is_file():
        return eng.resolve(strict=True), find_binary_runtime_receipt(eng)
    raise RuntimeError("engine_binary_not_found")


class _SpeedSpec(TypedDict):
    model_path: str
    model_name: str
    engine_path: str
    engine_name: str
    runtime_receipt: str | None
    context_size: int


@dataclass(frozen=True)
class _FallbackCandidateInputs:
    preflight_json: Path
    bundle_json: Path
    results_dir: Path
    cand_dir: Path
    engine_bin: Path
    context_size: int
    port: int


def _create_fallback_prism_candidate(inputs: _FallbackCandidateInputs) -> Path:
    system = platform.system()
    selected, bundle = selected_preflight(inputs.preflight_json, system), read_json(inputs.bundle_json)
    engine_id = asset_identity(inputs.engine_bin.resolve(strict=True))
    model_id = stat_identity(Path(selected["model_path"]))
    metadata, template_raw = model_template(model_id.path)
    patterns = ("*.dylib",) if system == "Darwin" else ("*.dll",) if system == "Windows" else ("*.so*",)
    lib_map = libraries(Path(engine_id.path), patterns)
    try:
        release = resolve_llama_server_release(query_version(Path(engine_id.path), LLAMA_SERVER_VERSION_PATTERN))
    except (PreparationError, OSError, subprocess.SubprocessError):
        release = RELEASE
    manifest_path = inputs.cand_dir / "engine-sha256.json"
    template_path = inputs.cand_dir / "chat-template.jinja"
    max_tokens = resolve_max_tokens(bundle, selected["context_size"], reasoning_mode="off")
    env_snap = environment_snapshot()
    config = build_macos_config(
        PlatformCandidateInputs(
            selected=selected,
            model=model_id,
            metadata=metadata,
            template=template_raw.decode(),
            template_path=template_path,
            engine=engine_id,
            bundle_path=inputs.bundle_json.resolve(),
            bundle_version=str(bundle["version"]),
            results=inputs.results_dir.resolve(),
            repo="local",
            revision=None,
            port=inputs.port,
            max_tokens=max_tokens,
            reasoning_mode="off",
        ),
        manifest_path=manifest_path,
        release=release,
        environment=env_snap,
    )
    device = config["device"]
    assert isinstance(device, dict)
    if system == "Linux":
        device["id"] = "LAB-LINUX-001"
        _apply_linux_fallback_conditions(config, env_snap)
    elif system == "Windows":
        device["id"] = "LAB-WINDOWS-001"
    apply_recipe(config, metadata, inputs.context_size)
    experiment_for(config, bundle)
    validate_document("config", config)
    output = NewDirectory(
        inputs.cand_dir,
        (inputs.preflight_json, inputs.bundle_json, Path(engine_id.path), Path(model_id.path)),
    )
    output.write("chat-template.jinja", template_raw)
    if asset_identity(template_path).sha256 != sha256(template_raw):
        raise RuntimeError("serialization_mismatch")
    output.json("engine-sha256.json", lib_map)
    candidate = output.write("candidate.toml", render(config).encode())
    finish(output, "preparation.json", "config_candidate.v1", {**base_details(output.path), "candidate": str(candidate)})
    return candidate


def _community_speed_extra_kwargs(
    system: str, engine_bin: Path | None, receipt: Path | None,
) -> dict[str, Path] | None:
    if system == "Windows" and receipt is not None:
        return {"runtime_receipt": receipt}
    if system == "Darwin" and engine_bin is not None and receipt is None:
        return {"engine_path": engine_bin}
    return None


def _try_create_community_speed_candidate(
    spec: _SpeedSpec,
    *,
    ops_dir: Path,
    batch_dir: Path,
    preflight_json: Path,
    cand_dir: Path,
    port: int,
) -> tuple[Path | None, Path | None]:
    engine_bin, receipt = _resolve_binary_or_receipt(spec)
    system = platform.system()
    extra_kw = _community_speed_extra_kwargs(system, engine_bin, receipt)
    if extra_kw is None:
        return None, engine_bin
    c_code, c_res = execute_community(CommandRequest(
        "config create", workspace=ops_dir, bundle_path=Path(BUNDLE_ID),
        benchmark_profile="context-speed", context_size=spec["context_size"],
        preflight=preflight_json, output_root=batch_dir, port=port, out=cand_dir, **extra_kw,
    ))
    if c_code == 0:
        return cand_dir / "candidate.toml", engine_bin
    if system == "Windows" and engine_bin is None:
        raise RuntimeError(c_res.limitations[0] if c_res.limitations else "candidate_create_failed")
    return None, engine_bin


def _prepare_speed_candidate_sync(spec: _SpeedSpec, ops_dir: Path, batch_dir: Path) -> tuple[Path, int]:
    code, res = execute_community(CommandRequest("init", community_bundle=BUNDLE_ID, out=ops_dir))
    if code != 0:
        raise RuntimeError(res.limitations[0] if res.limitations else "workspace_init_failed")
    preflight_dir = ops_dir / "preflight" / "selected"
    d_code, d_res = device.execute(CommandRequest("device-check", model_path=Path(spec["model_path"]), out=preflight_dir))
    if d_code != 0:
        raise RuntimeError(d_res.limitations[0] if d_res.limitations else "device_preflight_blocked")
    preflight_json = preflight_dir / "device-preflight.json"

    port, cand_dir = allocate_port(), ops_dir / "candidates" / "selected"
    community_candidate, engine_bin = _try_create_community_speed_candidate(
        spec, ops_dir=ops_dir, batch_dir=batch_dir, preflight_json=preflight_json, cand_dir=cand_dir, port=port,
    )
    if community_candidate is not None:
        return community_candidate, port

    if engine_bin is None:
        raise RuntimeError("engine_binary_not_found")
    candidate = _create_fallback_prism_candidate(
        _FallbackCandidateInputs(
            preflight_json=preflight_json,
            bundle_json=ops_dir / "bundles" / f"{BUNDLE_ID}.json",
            results_dir=batch_dir,
            cand_dir=cand_dir,
            engine_bin=engine_bin,
            context_size=spec["context_size"],
            port=port,
        )
    )
    return candidate, port


def _build_speed_service_plan(candidate_toml: Path) -> dict:
    return build_temp_service_plan(candidate_toml, default_family="llama-cpp", default_adapter="prism_llama_server_v1")


def _bind_and_plan_speed_sync(candidate_toml: Path, ops_dir: Path, server_pid: int, endpoint_url: str) -> Path:
    bound_toml = bind_candidate_sync(
        candidate_toml, server_pid, endpoint_url, ops_dir / "bound" / "selected", execute_fn=execute_community
    )
    plan_dir = ops_dir / "plans" / "selected"
    p_code, p_res = context_speed_app.execute(
        CommandRequest("plan", preset="context-speed", config=load_config(bound_toml), out=plan_dir)
    )
    if p_code != 0:
        raise RuntimeError(p_res.limitations[0] if p_res.limitations else "speed_plan_failed")
    return plan_dir / "plan.json"


def _count_sealed_speed_trials(batch_dir: Path) -> int:
    runs_dir = batch_dir / "runs"
    return sum(1 for p in runs_dir.iterdir() if p.is_dir() and (p / "manifest.json").is_file()) if runs_dir.is_dir() else 0


async def run_context_speed_job(
    *, job_dir: Path, spec: dict, record: dict, supervisor, executor,
    exec_lock: asyncio.Lock, save_fn, event_fn,
) -> None:
    ops_dir, batch_dir = job_dir / "ops", job_dir / "results" / "context-speed-batch"
    cancel_marker, temp_service_id = job_dir / CANCEL_MARKER_FILENAME, None

    async def set_speed_stage(stage: str, *, state: str | None = None, completed: int | None = None, **extra) -> None:
        if isinstance(record.get("context_speed"), dict) or stage not in ("cancelled", "failed"):
            speed_info = {**dict(record.get("context_speed") or {}), "stage": stage}
            if completed is not None:
                speed_info["completed"] = completed
            record["context_speed"] = speed_info
        record["preparation_stage"] = "" if stage in ("measuring", "done") else stage
        if state is not None:
            set_status(record, state)
        record.update(extra)
        save_fn(record)
        await event_fn(EVENT_JOB_UPDATED, dict(record))

    try:
        async with exec_lock:
            record["started_at"], record["queued"] = record.get("started_at") or now_iso(), False
            await set_speed_stage("preparing", state="starting", completed=0)
            candidate_toml, port = await asyncio.to_thread(_prepare_speed_candidate_sync, spec, ops_dir, batch_dir)

            await set_speed_stage("binding")
            plan = await asyncio.to_thread(_build_speed_service_plan, candidate_toml)
            temp_service_id, ep = await start_temp_service(
                supervisor, plan, port, spec, cancel_marker, wait_fn=wait_temp_service_ready
            )
            verify_service_identity(ep, ticks_fn=process_start_ticks)

            await set_speed_stage("planning")
            plan_json = await asyncio.to_thread(
                _bind_and_plan_speed_sync, candidate_toml, ops_dir, int(ep["server_pid"]), str(ep["url"])
            )

            await set_speed_stage("measuring", state="running", completed=0)
            stop_poll, last_completed = asyncio.Event(), 0

            async def _poll_once() -> None:
                nonlocal last_completed
                count = await asyncio.to_thread(_count_sealed_speed_trials, batch_dir)
                if count > last_completed:
                    last_completed = min(count, 5)
                    await set_speed_stage("measuring", completed=last_completed)

            poll_task = asyncio.create_task(run_polling_task(stop_poll, SPEED_POLL_INTERVAL, _poll_once))
            try:
                code, result = await executor(CommandRequest("run", frozen_plan=plan_json, output_root=batch_dir))
            finally:
                stop_poll.set()
                await asyncio.gather(poll_task, return_exceptions=True)

            record.update(code=code, evidence_dir=str(batch_dir), run_path=str(batch_dir), result=asdict(result))
            await set_speed_stage("reading")
            s_code, s_res = await asyncio.to_thread(
                context_speed_app.execute, CommandRequest("speed-results", batch=batch_dir)
            )
            details = s_res.details if isinstance(s_res.details, dict) else None
            done_count = last_completed
            if details is not None and details.get("read_state") == "readable":
                write_atomic_json(job_dir / SPEED_RESULT_FILENAME, details, ensure_ascii=False)
                if isinstance(samples := details.get("samples"), list):
                    done_count = len(samples)

            if code == 0 and s_code == 0:
                await set_speed_stage("done", state="done", completed=done_count, finished_at=now_iso())
                return
            if code == 130 or cancel_marker.exists():
                await set_speed_stage("cancelled", state="cancelled", completed=done_count, finished_at=now_iso())
                return

            err_code = (
                str(result.limitations[0]) if code != 0 and result.limitations
                else str(details["error"].get("code") or "context_speed_failed") if details and isinstance(details.get("error"), dict)
                else str(result.limitations[0]) if result.limitations
                else "context_speed_failed"
            )
            await set_speed_stage(
                "failed", state="failed", completed=done_count, finished_at=now_iso(),
                error={"code": err_code, "message": err_code, "limitations": [err_code]},
            )
    except asyncio.CancelledError:
        await set_speed_stage("cancelled", state="cancelled", code=130, finished_at=now_iso())
    except Exception as exc:
        await set_speed_stage("failed", state="failed", code=4, finished_at=now_iso(), error=format_job_error(exc))
    finally:
        if await stop_temp_service(supervisor, temp_service_id, record=record) is not None:
            save_fn(record)
            with suppress(asyncio.CancelledError):
                await event_fn(EVENT_JOB_UPDATED, dict(record))
