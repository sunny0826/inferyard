"""Remote candidate_run benchmark orchestration, live JSONL progress, and Studio v3 report export."""

from __future__ import annotations

import asyncio
import json
import re
from contextlib import suppress
from dataclasses import asdict
from pathlib import Path
from urllib.parse import urlsplit

from inferyard.application import engine_detect
from inferyard.application.preparation import execute_community
from inferyard.application.types import CommandRequest
from inferyard.config.loader import load_config
from inferyard.contracts.engine_profiles import backend_from_loaded_config
from inferyard.contracts.json_digest import JSONRecord
from inferyard.contracts.node_protocol import (
    CANCEL_MARKER_FILENAME, EVENT_JOB_PROGRESS, EVENT_JOB_UPDATED,
)
from inferyard.node import dirty_recovery, service_probe
from inferyard.node._common import (
    bind_candidate_sync, build_initial_job_record, build_temp_service_plan, format_job_error,
    now_iso, run_polling_task, start_temp_service, stop_temp_service, verify_service_identity,
    write_atomic_json,
)
from inferyard.node.diagnostics import wait_temp_service_ready
from inferyard.node.job_live_tail import LiveRunTailer, append_rolling_resources
from inferyard.node.report_export import export_report, iter_job_run_dirs
from inferyard.node.run_exclusivity import start_watch as start_exclusivity_watch
from inferyard.platforms.identity import process_start_ticks
from inferyard.provisioning.runtime_profiles import load_profile

_SAFE_BUNDLE_RE = re.compile(r"^[A-Za-z0-9._-]{1,128}$")
LIVE_TAIL_INTERVAL = 0.25


def build_initial_candidate_record(job_id: str, spec: dict, *, queued: bool) -> dict:
    return build_initial_job_record(
        job_id,
        "run",
        queued=queued,
        extra={
            "bundle": spec["bundles"][0], "bundles": list(spec["bundles"]),
            "model_name": spec["model_name"], "engine_name": spec["engine_name"],
            "engine_family": spec["engine_family"], "backend": spec.get("backend") or "",
            "reasoning_mode": spec["reasoning_mode"] or "",
            "exclusivity": spec["initial_exclusivity"], "run_id": None, "remote_report_id": None,
        },
    )


def validate_candidate_run_params(params: dict) -> dict:
    model_raw = params.get("model_path") or params.get("model")
    engine_raw = params.get("installation") or params.get("engine_path") or params.get("engine")
    if not isinstance(model_raw, str) or not model_raw.strip():
        raise ValueError("model_path is required")
    if not isinstance(engine_raw, str) or not engine_raw.strip():
        raise ValueError("engine_path is required")
    bundles_raw = params.get("bundles")
    if not isinstance(bundles_raw, list) or not bundles_raw:
        raise ValueError("bundles must contain at least 1 bundle ID")
    bundles: list[str] = []
    for item in bundles_raw:
        if not isinstance(item, str) or not _SAFE_BUNDLE_RE.fullmatch(bid := item.strip()):
            raise ValueError("invalid bundle ID")
        if bid in (".", "..") or bid in bundles:
            raise ValueError("duplicate or invalid bundle ID")
        bundles.append(bid)
    if (ctx := params.get("context_size")) is not None and (type(ctx) is not int or ctx <= 0):
        raise ValueError("invalid context_size")
    if (mode := params.get("reasoning_mode")) is not None and (not isinstance(mode, str) or mode.strip() not in ("", "off", "on")):
        raise ValueError("invalid reasoning_mode")
    if (reuse_sid := params.get("reuse_service_id") or params.get("service_id")) is not None and (
        not isinstance(reuse_sid, str) or not reuse_sid.strip()
    ):
        raise ValueError("invalid reuse_service_id")
    return {
        "model_path": model_raw.strip(),
        "model_name": str(params.get("model_name") or Path(model_raw.strip()).stem),
        "engine_path": str(params.get("engine_path") or params.get("engine") or engine_raw).strip(),
        "engine_name": str(params.get("engine_name") or ""),
        "engine_family": str(params.get("engine_family") or params.get("family") or "").strip(),
        "installation": str(params["installation"]).strip() if params.get("installation") else None,
        "runtime_receipt": str(params["runtime_receipt"]).strip() if params.get("runtime_receipt") else None,
        "bundles": bundles,
        "context_size": ctx,
        "reasoning_mode": mode.strip() if isinstance(mode, str) and mode.strip() else None,
        "backend": str(params.get("backend") or "").strip(),
        "reuse_service_id": reuse_sid.strip() if isinstance(reuse_sid, str) else None,
        "initial_exclusivity": str(params.get("initial_exclusivity") or ""),
    }


def _exe_from_receipt(rec_file: Path) -> Path:
    profile, _ = load_profile(json.loads(rec_file.read_text(encoding="utf-8"))["profile"])
    return (rec_file.parent / profile["engine_binary"]).resolve(strict=True)


def _resolve_installation_for_candidate(spec: dict, ops_dir: Path) -> tuple[Path, str]:
    for candidate in (spec["installation"], spec["engine_path"]):
        if not candidate:
            continue
        p = Path(candidate)
        inst_file = p / "installation.json" if p.is_dir() else p
        if inst_file.name == "installation.json" and inst_file.is_file():
            doc = json.loads(inst_file.read_text(encoding="utf-8"))
            return inst_file, str(doc.get("family") or spec["engine_family"] or "")

    eng_path, receipt_raw, exe_path = Path(spec["engine_path"]), spec["runtime_receipt"], None
    if receipt_raw:
        exe_path = _exe_from_receipt(Path(receipt_raw))
    elif eng_path.is_dir():
        exe_path = service_probe.resolve_engine_dir_binary(eng_path)
    elif eng_path.is_file():
        if eng_path.name == "runtime-receipt.json":
            exe_path = _exe_from_receipt(eng_path)
        elif (found_rec := service_probe.find_binary_runtime_receipt(eng_path)) is not None:
            exe_path = _exe_from_receipt(found_rec)
        else:
            exe_path = eng_path.resolve(strict=True)
    if exe_path is None or not exe_path.is_file():
        raise RuntimeError("engine_binary_not_found")

    family = spec["engine_family"] or "llama-cpp"
    inst_file = ops_dir / "auto-installation" / "installation.json"
    code, res = engine_detect.execute(
        CommandRequest("engine init-installation", family=family, executable=exe_path, out=inst_file)
    )
    if code != 0:
        raise RuntimeError(res.limitations[0] if res.limitations else "engine_installation_init_failed")
    return inst_file, family


def _reused_endpoint_target(reused_ep: JSONRecord | None) -> tuple[int, int | None, str | None]:
    if reused_ep is None:
        return service_probe.allocate_port(), None, None
    if not (port := urlsplit(str(reused_ep["url"])).port):
        raise RuntimeError("invalid_reused_service_endpoint")
    served = str(reused_ep.get("served_model") or "").strip() or None
    return port, int(str(reused_ep["server_pid"])), served


def _prepare_candidates_sync(
    spec: JSONRecord, ops_dir: Path, results_root: Path, reused_ep: JSONRecord | None
) -> tuple[list[tuple[str, Path]], int, str]:
    (ops_dir / "candidates").mkdir(parents=True, exist_ok=True)
    (ops_dir / "bound").mkdir(parents=True, exist_ok=True)
    installation_path, family = _resolve_installation_for_candidate(spec, ops_dir)
    port, server_pid, reused_served = _reused_endpoint_target(reused_ep)

    raw_bundles = spec.get("bundles")
    bundle_names = [str(b) for b in raw_bundles] if isinstance(raw_bundles, list) else []
    bundle_paths = [Path(b) for b in bundle_names]
    out_paths = [ops_dir / "candidates" / b for b in bundle_names]
    ctx_raw, rm_raw = spec.get("context_size"), spec.get("reasoning_mode")
    c_code, c_res = execute_community(CommandRequest(
        "config create", installation=installation_path, model_path=Path(str(spec["model_path"])),
        bundle_path=bundle_paths[0], bundle_paths=bundle_paths, output_root=results_root,
        port=port, context_size=ctx_raw if isinstance(ctx_raw, int) else None,
        reasoning_mode=str(rm_raw) if isinstance(rm_raw, str) else None,
        served_model=reused_served,
        server_pid=server_pid, out=out_paths[0], out_paths=out_paths,
    ))
    if c_code != 0:
        raise RuntimeError(c_res.limitations[0] if c_res.limitations else "candidate_create_failed")
    return [(b, d / "candidate.toml") for b, d in zip(bundle_names, out_paths, strict=True)], port, family


def _bind_and_load_sync(candidate_toml: Path, active_ep: dict, bound_dir: Path):
    bound_toml = bind_candidate_sync(
        candidate_toml, int(active_ep["server_pid"]), str(active_ep["url"]), bound_dir, execute_fn=execute_community
    )
    return bound_toml, load_config(bound_toml)


def _build_temp_service_plan(candidate_toml: Path) -> dict:
    return build_temp_service_plan(candidate_toml, default_adapter="local_openai_v1")


def _discover_latest_run_dir(results_root: Path, known: set[Path]) -> Path | None:
    candidates = [p for p in iter_job_run_dirs(results_root, markers=("inputs.json", "events.jsonl")) if p not in known]
    return max(candidates, key=lambda d: d.stat().st_mtime_ns) if candidates else None


async def run_candidate_job(
    *, state_dir: Path, job_dir: Path, spec: dict, record: dict, supervisor, executor,
    exec_lock: asyncio.Lock, save_fn, event_fn,
) -> None:
    job_id, ops_dir, results_root = record["job_id"], job_dir / "ops", job_dir / "results"
    results_root.mkdir(parents=True, exist_ok=True)
    cancel_marker, temp_service_id = job_dir / CANCEL_MARKER_FILENAME, None
    stop_watch, watch_task = asyncio.Event(), None

    async def set_stage(stage: str, **extra) -> None:
        record["preparation_stage"] = stage
        record.update(extra)
        save_fn(record)
        await event_fn(EVENT_JOB_UPDATED, dict(record))

    try:
        async with exec_lock:
            record["started_at"] = record.get("started_at") or now_iso()
            await set_stage("preparing", queued=False)

            reused_ep: dict | None = None
            if spec["reuse_service_id"]:
                reused_ep = supervisor.endpoint(spec["reuse_service_id"])
                verify_service_identity(reused_ep, ticks_fn=process_start_ticks)

            prepared, port, family = await asyncio.to_thread(
                _prepare_candidates_sync, spec, ops_dir, results_root, reused_ep
            )
            record["engine_family"] = family

            if reused_ep is None:
                await set_stage("starting_engine")
                plan = await asyncio.to_thread(_build_temp_service_plan, prepared[0][1])
                temp_service_id, active_ep = await start_temp_service(
                    supervisor, plan, port, spec, cancel_marker, wait_fn=wait_temp_service_ready
                )
            else:
                active_ep = reused_ep

            async def publish_exclusivity() -> None:
                save_fn(record)
                await event_fn(EVENT_JOB_UPDATED, dict(record))

            watch_task = start_exclusivity_watch(record, active_ep, stop_watch, publish_exclusivity)
            completed_runs, seen_run_dirs, rolling_resources = [], set(), []

            for bundle_id, candidate_toml in prepared:
                if cancel_marker.exists():
                    raise asyncio.CancelledError
                verify_service_identity(active_ep, ticks_fn=process_start_ticks)
                await set_stage("binding", bundle=bundle_id, candidate_path=str(candidate_toml))
                bound_toml, loaded = await asyncio.to_thread(
                    _bind_and_load_sync, candidate_toml, active_ep, ops_dir / "bound" / bundle_id
                )
                b = backend_from_loaded_config(loaded)
                await set_stage(
                    "", state="running", status="running", config_path=str(bound_toml), **({"backend": b} if b else {})
                )

                tailer_holder: dict[str, LiveRunTailer | None] = {"tailer": None}
                stop_tail = asyncio.Event()

                async def _flush_tail_once(holder: dict[str, LiveRunTailer | None] = tailer_holder) -> None:
                    nonlocal rolling_resources
                    if holder["tailer"] is None and (found := _discover_latest_run_dir(results_root, seen_run_dirs)):
                        holder["tailer"] = LiveRunTailer(found)
                        record.update(run_id=found.name, run_path=str(found))
                    if (tailer := holder["tailer"]) is None:
                        return
                    changed, prog, pts = await asyncio.to_thread(tailer.poll)
                    if not changed:
                        return
                    if pts:
                        rolling_resources = append_rolling_resources(rolling_resources, pts)
                    record.update(progress=prog, resources=rolling_resources)
                    save_fn(record)
                    await event_fn(EVENT_JOB_PROGRESS, {
                        "job_id": job_id, "task_id": job_id, "run_id": tailer.run_id,
                        "progress": prog, "resources": pts,
                    })

                tail_task = asyncio.create_task(run_polling_task(stop_tail, LIVE_TAIL_INTERVAL, _flush_tail_once))
                try:
                    code, result = await executor(dirty_recovery.run_request(loaded, results_root, active_ep))
                finally:
                    stop_tail.set()
                    await asyncio.gather(tail_task, return_exceptions=True)
                await _flush_tail_once()

                if result.evidence_dir:
                    seen_run_dirs.add(Path(result.evidence_dir))
                    record.update(evidence_dir=result.evidence_dir, run_path=result.evidence_dir, run_id=result.run_id)
                record.update(result=asdict(result), code=code)

                if code != 0:
                    final = "cancelled" if (code == 130 or cancel_marker.exists()) else "failed"
                    extra: dict = {"state": final, "status": final, "finished_at": now_iso()}
                    if final == "failed":
                        reason = result.limitations[0] if result.limitations else "run_failed"
                        extra["error"] = {"code": reason, "message": reason, "limitations": list(result.limitations)}
                    await set_stage("", **extra)
                    return
                if result.evidence_dir:
                    completed_runs.append(result.evidence_dir)

            stop_watch.set()
            await asyncio.gather(watch_task, return_exceptions=True)
            report_id = f"report-{job_id}"
            report_dir = state_dir / "reports" / report_id
            report_dir.parent.mkdir(parents=True, exist_ok=True)
            exported = await asyncio.to_thread(
                export_report, state_dir=state_dir, run_paths=completed_runs, out=str(report_dir)
            )
            write_atomic_json(report_dir / "provenance.json", {
                "verified_from_raw": bool(exported.get("verified_from_raw")),
                "verification": exported.get("verification", "raw_evidence"),
                "run_paths": completed_runs, "exclusivity": str(record.get("exclusivity") or ""),
            })
            await set_stage(
                "", state="done", status="done", code=0, finished_at=now_iso(),
                run_paths=completed_runs, remote_report_id=report_id,
            )
    except asyncio.CancelledError:
        await set_stage("", state="cancelled", status="cancelled", code=130, finished_at=now_iso())
    except Exception as exc:
        await set_stage("", state="failed", status="failed", code=4, finished_at=now_iso(), error=format_job_error(exc))
    finally:
        stop_watch.set()
        if watch_task is not None:
            await asyncio.gather(watch_task, return_exceptions=True)
        if await stop_temp_service(supervisor, temp_service_id, record=record) is not None:
            save_fn(record)
            with suppress(asyncio.CancelledError):
                await event_fn(EVENT_JOB_UPDATED, dict(record))
