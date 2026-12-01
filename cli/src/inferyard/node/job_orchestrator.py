"""Remote candidate_run benchmark orchestration, live JSONL progress, and Studio v3 report export."""

from __future__ import annotations

import asyncio
import json
import re
from dataclasses import asdict
from datetime import UTC, datetime
from pathlib import Path
from urllib.parse import urlsplit

from inferyard.application import community, engine_detect
from inferyard.application.types import CommandRequest
from inferyard.config.loader import load_config
from inferyard.config.local_engines.inspection import describe as describe_candidate
from inferyard.contracts.node_protocol import CANCEL_MARKER_FILENAME, EVENT_JOB_PROGRESS
from inferyard.node.job_live_tail import LiveRunTailer, append_rolling_resources
from inferyard.node.report_export import export_report, iter_job_run_dirs
from inferyard.node.run_exclusivity import start_watch as start_exclusivity_watch
from inferyard.node.service_probe import (
    allocate_port,
    find_binary_runtime_receipt,
    resolve_engine_dir_binary,
)
from inferyard.platforms.identity import process_start_ticks
from inferyard.provisioning.runtime_profiles import load_profile

_SAFE_BUNDLE_RE = re.compile(r"^[A-Za-z0-9._-]{1,128}$")
LIVE_TAIL_INTERVAL = 0.25


def _now_iso() -> str:
    return datetime.now(UTC).isoformat()


def build_initial_candidate_record(job_id: str, spec: dict, *, queued: bool) -> dict:
    return {
        "job_id": job_id,
        "task_id": job_id,
        "kind": "run",
        "status": "starting",
        "state": "starting",
        "queued": queued,
        "preparation_stage": "preparing",
        "bundle": spec["bundles"][0],
        "bundles": list(spec["bundles"]),
        "model_name": spec["model_name"],
        "engine_name": spec["engine_name"],
        "engine_family": spec["engine_family"],
        "backend": spec.get("backend") or "",
        "reasoning_mode": spec["reasoning_mode"] or "",
        "exclusivity": spec["initial_exclusivity"],
        "code": None,
        "created_at": _now_iso(),
        "started_at": None,
        "finished_at": None,
        "evidence_dir": None,
        "run_path": None,
        "run_id": None,
        "remote_report_id": None,
    }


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
        if not isinstance(item, str) or not _SAFE_BUNDLE_RE.fullmatch(item.strip()):
            raise ValueError("invalid bundle ID")
        bid = item.strip()
        if bid in (".", "..") or bid in bundles:
            raise ValueError("duplicate or invalid bundle ID")
        bundles.append(bid)

    ctx = params.get("context_size")
    if ctx is not None and (type(ctx) is not int or ctx <= 0):
        raise ValueError("invalid context_size")

    mode = params.get("reasoning_mode")
    if mode is not None and (not isinstance(mode, str) or mode.strip() not in ("", "off", "on")):
        raise ValueError("invalid reasoning_mode")

    reuse_sid = params.get("reuse_service_id") or params.get("service_id")
    if reuse_sid is not None and (not isinstance(reuse_sid, str) or not reuse_sid.strip()):
        raise ValueError("invalid reuse_service_id")

    return {
        "model_path": model_raw.strip(),
        "model_name": str(params.get("model_name") or Path(model_raw.strip()).stem),
        "engine_path": str(params.get("engine_path") or params.get("engine") or engine_raw).strip(),
        "engine_name": str(params.get("engine_name") or ""),
        "engine_family": str(params.get("engine_family") or params.get("family") or "").strip(),
        "installation": (
            str(params["installation"]).strip() if params.get("installation") else None
        ),
        "runtime_receipt": (
            str(params["runtime_receipt"]).strip() if params.get("runtime_receipt") else None
        ),
        "bundles": bundles,
        "context_size": ctx,
        "reasoning_mode": mode.strip() if isinstance(mode, str) and mode.strip() else None,
        "backend": str(params.get("backend") or "").strip(),
        "reuse_service_id": reuse_sid.strip() if isinstance(reuse_sid, str) else None,
        "initial_exclusivity": str(params.get("initial_exclusivity") or ""),
    }


def _exe_from_receipt(rec_file: Path) -> Path:
    rec_doc = json.loads(rec_file.read_text(encoding="utf-8"))
    profile, _ = load_profile(rec_doc["profile"])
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

    eng_path = Path(spec["engine_path"])
    receipt_raw = spec["runtime_receipt"]
    exe_path: Path | None = None
    if receipt_raw:
        exe_path = _exe_from_receipt(Path(receipt_raw))
    elif eng_path.is_dir():
        exe_path = resolve_engine_dir_binary(eng_path)
    elif eng_path.is_file():
        if eng_path.name == "runtime-receipt.json":
            exe_path = _exe_from_receipt(eng_path)
        elif (found_rec := find_binary_runtime_receipt(eng_path)) is not None:
            exe_path = _exe_from_receipt(found_rec)
        else:
            exe_path = eng_path.resolve(strict=True)
    if exe_path is None or not exe_path.is_file():
        raise RuntimeError("engine_binary_not_found")

    family = spec["engine_family"] or "llama-cpp"
    inst_file = ops_dir / "auto-installation" / "installation.json"
    code, res = engine_detect.execute(
        CommandRequest(
            "engine init-installation", family=family, executable=exe_path, out=inst_file
        )
    )
    if code != 0:
        raise RuntimeError(
            res.limitations[0] if res.limitations else "engine_installation_init_failed"
        )
    return inst_file, family


def _prepare_candidates_sync(
    spec: dict, ops_dir: Path, results_root: Path, reused_ep: dict | None
) -> tuple[list[tuple[str, Path]], int, str]:
    code, init_res = community.execute(
        CommandRequest("init", community_bundles=spec["bundles"], out=ops_dir)
    )
    if code != 0:
        raise RuntimeError(
            init_res.limitations[0] if init_res.limitations else "workspace_init_failed"
        )
    installation_path, family = _resolve_installation_for_candidate(spec, ops_dir)
    if reused_ep is not None:
        port = urlsplit(reused_ep["url"]).port
        if not port:
            raise RuntimeError("invalid_reused_service_endpoint")
        server_pid = int(reused_ep["server_pid"])
    else:
        port = allocate_port()
        server_pid = None

    mode = spec["reasoning_mode"]
    bundle_paths = [ops_dir / "bundles" / f"{bundle_id}.json" for bundle_id in spec["bundles"]]
    out_paths = [ops_dir / "candidates" / bundle_id for bundle_id in spec["bundles"]]
    req = CommandRequest(
        "config create",
        installation=installation_path,
        model_path=Path(spec["model_path"]),
        bundle_path=bundle_paths[0],
        bundle_paths=bundle_paths,
        output_root=results_root,
        port=port,
        context_size=spec["context_size"],
        reasoning_mode=mode,
        server_pid=server_pid,
        out=out_paths[0],
        out_paths=out_paths,
    )
    c_code, c_res = community.execute(req)
    if c_code != 0:
        raise RuntimeError(
            c_res.limitations[0] if c_res.limitations else "candidate_create_failed"
        )
    prepared: list[tuple[str, Path]] = [
        (bundle_id, out_dir / "candidate.toml")
        for bundle_id, out_dir in zip(spec["bundles"], out_paths, strict=True)
    ]
    return prepared, port, family


def _build_temp_service_plan(candidate_toml: Path) -> dict:
    desc = describe_candidate(CommandRequest("config describe", candidate=candidate_toml))
    launch = desc["launch"]
    return {
        "argv": list(launch["argv"]),
        "working_directory": launch.get("working_directory"),
        "environment": dict(launch.get("environment") or {}),
        "endpoint": desc["endpoint"]["url"],
        "family": desc["family"],
        "adapter": desc.get("adapter") or "local_openai_v1",
        "model_path": desc["assets"]["model"]["path"],
        "context_size": desc["conditions"]["context_size"],
    }


def _discover_latest_run_dir(results_root: Path, known: set[Path]) -> Path | None:
    candidates = [
        p
        for p in iter_job_run_dirs(results_root, markers=("inputs.json", "events.jsonl"))
        if p not in known
    ]
    if not candidates:
        return None
    return max(candidates, key=lambda d: d.stat().st_mtime_ns)


async def run_candidate_job(
    *,
    state_dir: Path,
    job_dir: Path,
    spec: dict,
    record: dict,
    supervisor,
    executor,
    exec_lock: asyncio.Lock,
    save_fn,
    event_fn,
) -> None:
    job_id = record["job_id"]
    ops_dir = job_dir / "ops"
    results_root = job_dir / "results"
    results_root.mkdir(parents=True, exist_ok=True)
    cancel_marker = job_dir / CANCEL_MARKER_FILENAME
    temp_service_id: str | None = None
    stop_watch = asyncio.Event()
    watch_task: asyncio.Task | None = None

    async def set_stage(stage: str, **extra) -> None:
        record["preparation_stage"] = stage
        record.update(extra)
        save_fn(record)
        await event_fn(EVENT_JOB_UPDATED_NAME, dict(record))

    EVENT_JOB_UPDATED_NAME = "job.updated"

    try:
        async with exec_lock:
            record["started_at"] = record.get("started_at") or _now_iso()
            await set_stage("preparing", queued=False)

            reused_ep: dict | None = None
            if spec["reuse_service_id"]:
                reused_ep = supervisor.endpoint(spec["reuse_service_id"])
                if process_start_ticks(reused_ep["server_pid"]) != reused_ep["process_start_ticks"]:
                    raise RuntimeError("service_identity_changed")

            prepared, port, family = await asyncio.to_thread(
                _prepare_candidates_sync, spec, ops_dir, results_root, reused_ep
            )
            record["engine_family"] = family

            if reused_ep is None:
                await set_stage("starting_engine")
                plan = await asyncio.to_thread(_build_temp_service_plan, prepared[0][1])
                started = await supervisor.start(
                    {
                        "plan": plan,
                        "port": port,
                        "model_name": spec["model_name"],
                        "engine_name": spec["engine_name"],
                    }
                )
                temp_service_id = started["service_id"]
                while True:
                    if cancel_marker.exists():
                        raise asyncio.CancelledError
                    svc_rec = supervisor.services.get(temp_service_id) or {}
                    st = svc_rec.get("status")
                    if st == "running":
                        break
                    if st != "starting":
                        raise RuntimeError(str(svc_rec.get("error") or "engine_start_failed"))
                    await asyncio.sleep(0.1)
                active_ep = supervisor.endpoint(temp_service_id)
            else:
                active_ep = reused_ep

            async def publish_exclusivity() -> None:
                save_fn(record)
                await event_fn(EVENT_JOB_UPDATED_NAME, dict(record))

            watch_task = start_exclusivity_watch(record, active_ep, stop_watch, publish_exclusivity)

            completed_runs: list[str] = []
            seen_run_dirs: set[Path] = set()
            rolling_resources: list[dict] = []

            for bundle_id, candidate_toml in prepared:
                if cancel_marker.exists():
                    raise asyncio.CancelledError
                if process_start_ticks(active_ep["server_pid"]) != active_ep["process_start_ticks"]:
                    raise RuntimeError("service_identity_changed")

                await set_stage(
                    "binding",
                    bundle=bundle_id,
                    candidate_path=str(candidate_toml),
                )
                bound_dir = ops_dir / "bound" / bundle_id
                b_code, b_res = await asyncio.to_thread(
                    community.execute,
                    CommandRequest(
                        "config bind",
                        candidate=candidate_toml,
                        server_pid=int(active_ep["server_pid"]),
                        endpoint_url=str(active_ep["url"]),
                        out=bound_dir,
                    ),
                )
                if b_code != 0:
                    raise RuntimeError(
                        b_res.limitations[0] if b_res.limitations else "candidate_bind_failed"
                    )
                bound_toml = bound_dir / "config.toml"
                loaded = await asyncio.to_thread(load_config, bound_toml)
                loaded_cfg = getattr(loaded, "config", None)
                if hasattr(loaded_cfg, "to_dict"):
                    loaded_cfg = loaded_cfg.to_dict()
                engine_cfg = loaded_cfg.get("engine") if isinstance(loaded_cfg, dict) else None
                actual_backend = (
                    str(engine_cfg.get("backend") or "").strip()
                    if isinstance(engine_cfg, dict)
                    else ""
                )
                stage_extra: dict[str, object] = {"config_path": str(bound_toml)}
                if actual_backend:
                    stage_extra["backend"] = actual_backend
                await set_stage("", **stage_extra)

                tailer_holder: dict[str, LiveRunTailer | None] = {"tailer": None}
                stop_tail = asyncio.Event()

                async def _flush_tail_once(
                    holder: dict[str, LiveRunTailer | None] = tailer_holder,
                ) -> None:
                    nonlocal rolling_resources
                    if holder["tailer"] is None:
                        found = _discover_latest_run_dir(results_root, seen_run_dirs)
                        if found is not None:
                            holder["tailer"] = LiveRunTailer(found)
                            record["run_id"] = found.name
                            record["run_path"] = str(found)
                    tailer = holder["tailer"]
                    if tailer is None:
                        return
                    changed, prog, pts = await asyncio.to_thread(tailer.poll)
                    if not changed:
                        return
                    if pts:
                        rolling_resources = append_rolling_resources(rolling_resources, pts)
                    record["progress"] = prog
                    record["resources"] = rolling_resources
                    save_fn(record)
                    await event_fn(
                        EVENT_JOB_PROGRESS,
                        {
                            "job_id": job_id,
                            "task_id": job_id,
                            "run_id": tailer.run_id,
                            "progress": prog,
                            "resources": pts,
                        },
                    )

                async def _tail_loop(
                    stop_ev: asyncio.Event = stop_tail,
                    flush_fn=_flush_tail_once,
                ) -> None:
                    while not stop_ev.is_set():
                        await flush_fn()
                        try:
                            await asyncio.wait_for(stop_ev.wait(), timeout=LIVE_TAIL_INTERVAL)
                        except TimeoutError:
                            continue

                tail_task = asyncio.create_task(_tail_loop())
                try:
                    code, result = await executor(
                        CommandRequest("run", config=loaded, output_root=results_root)
                    )
                finally:
                    stop_tail.set()
                    await asyncio.gather(tail_task, return_exceptions=True)
                await _flush_tail_once()

                if result.evidence_dir:
                    ev_path = Path(result.evidence_dir)
                    seen_run_dirs.add(ev_path)
                    record["evidence_dir"] = result.evidence_dir
                    record["run_path"] = result.evidence_dir
                    record["run_id"] = result.run_id
                record["result"] = asdict(result)
                record["code"] = code

                if code != 0:
                    final = "cancelled" if (code == 130 or cancel_marker.exists()) else "failed"
                    record.update(
                        state=final,
                        status=final,
                        preparation_stage="",
                        finished_at=_now_iso(),
                    )
                    if final == "failed":
                        reason = result.limitations[0] if result.limitations else "run_failed"
                        record["error"] = {
                            "code": reason,
                            "message": reason,
                            "limitations": list(result.limitations),
                        }
                    save_fn(record)
                    await event_fn(EVENT_JOB_UPDATED_NAME, dict(record))
                    return
                if result.evidence_dir:
                    completed_runs.append(result.evidence_dir)

            stop_watch.set()
            await asyncio.gather(watch_task, return_exceptions=True)
            report_id = f"report-{job_id}"
            report_dir = state_dir / "reports" / report_id
            report_dir.parent.mkdir(parents=True, exist_ok=True)
            exported = await asyncio.to_thread(
                export_report,
                state_dir=state_dir,
                run_paths=completed_runs,
                out=str(report_dir),
            )
            (report_dir / "provenance.json").write_text(
                json.dumps(
                    {
                        "verified_from_raw": bool(exported.get("verified_from_raw")),
                        "verification": exported.get("verification", "raw_evidence"),
                        "run_paths": completed_runs,
                    },
                    indent=2,
                )
                + "\n",
                encoding="utf-8",
            )
            record.update(
                state="done",
                status="done",
                code=0,
                preparation_stage="",
                finished_at=_now_iso(),
                run_paths=completed_runs,
                remote_report_id=report_id,
            )
            save_fn(record)
            await event_fn(EVENT_JOB_UPDATED_NAME, dict(record))
    except asyncio.CancelledError:
        record.update(
            state="cancelled",
            status="cancelled",
            code=130,
            preparation_stage="",
            finished_at=_now_iso(),
        )
        save_fn(record)
        await event_fn(EVENT_JOB_UPDATED_NAME, dict(record))
    except Exception as exc:
        msg = str(exc) or type(exc).__name__
        record.update(
            state="failed",
            status="failed",
            code=4,
            preparation_stage="",
            finished_at=_now_iso(),
            error={"code": msg, "message": msg, "limitations": [msg]},
        )
        save_fn(record)
        await event_fn(EVENT_JOB_UPDATED_NAME, dict(record))
    finally:
        stop_watch.set()
        if watch_task is not None:
            await asyncio.gather(watch_task, return_exceptions=True)
        if temp_service_id is not None:
            try:
                await supervisor.stop(temp_service_id)
            except Exception:
                pass
