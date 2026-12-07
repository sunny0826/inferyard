"""Remote benchmark jobs using the existing runner, HostLock and cancellation finalization."""

from __future__ import annotations

import asyncio
import json
import shutil
import time
import uuid
from contextlib import suppress
from dataclasses import asdict
from pathlib import Path
from typing import TYPE_CHECKING
from urllib.parse import urlsplit

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRows

from inferyard.application.types import CommandRequest
from inferyard.contracts.node_protocol import (
    CANCEL_MARKER_FILENAME, EVENT_JOB_UPDATED, JOB_ACTION_CANDIDATE_RUN, JOB_ACTION_CONTEXT_SPEED,
)
from inferyard.contracts.validation import Document
from inferyard.node._common import SAFE_ID_CHARS, now_iso, set_status, write_atomic_json

_LEGACY_STATES = {"finished": "done", "error": "failed", "blocked": "failed", "interrupted": "failed"}
_FORCE_CANCEL_CLEANUP_TIMEOUT = 5.0


def _validate_loopback(url: str) -> None:
    parsed = urlsplit(url)
    if parsed.scheme != "http" or parsed.hostname != "127.0.0.1":
        raise ValueError("remote jobs require a loopback endpoint")


def _validate_frozen_plan(plan_path: Path, expected: dict | None) -> None:
    from inferyard.config.plan_inputs import read_frozen_plan

    _, workloads = read_frozen_plan(plan_path)
    for loaded in workloads.values():
        endpoint = loaded.config.to_dict()["endpoint"]
        url = endpoint.get("url", "")
        _validate_loopback(url)
        if expected is not None and (url != expected.get("url") or endpoint.get("server_pid") != expected.get("server_pid")):
            raise ValueError("frozen plan endpoint does not match expected service binding")


def _prepare_rerun_binding(job_dir: Path, from_run: Path, endpoint: dict) -> Path | None:
    if not from_run.is_dir():
        return None
    from inferyard.contracts.engine_profiles import is_local
    from inferyard.errors import EvidenceError, UnsupportedFormat
    from inferyard.evidence.trial_evidence import TrialEvidence
    from inferyard.platforms.identity import process_start_ticks
    from inferyard.platforms.local_engines.service import bind_service
    from inferyard.platforms.startup_arguments import replace_arguments

    try:
        config = TrialEvidence(from_run, projection=True).input("config")
    except (OSError, EvidenceError, UnsupportedFormat, KeyError, ValueError):
        return None
    if not isinstance(config, dict) or not is_local(config):
        return None
    cfg = json.loads(json.dumps(config))
    new_url, old_url = urlsplit(endpoint["url"]), urlsplit(cfg["endpoint"]["url"])
    cfg["engine"]["startup_args"] = replace_arguments(
        cfg["engine"]["startup_args"],
        {"--host": new_url.hostname, "--port": str(new_url.port or (443 if new_url.scheme == "https" else 80))},
        expected_values={"--host": old_url.hostname},
    )
    cfg["endpoint"].update(
        url=endpoint["url"],
        server_pid=endpoint["server_pid"],
        process_start_ticks=endpoint.get("process_start_ticks") or process_start_ticks(endpoint["server_pid"]),
    )
    binding_path = job_dir / "service-binding.json"
    write_atomic_json(binding_path, bind_service(cfg))
    return binding_path


class JobRunner:
    def __init__(self, state_dir: Path, supervisor, *, event_sink=None, executor=None):
        self.state_dir = state_dir
        self.root = state_dir / "jobs"
        self.root.mkdir(parents=True, exist_ok=True)
        self.supervisor, self.event_sink, self.executor = supervisor, event_sink, executor
        self.jobs: dict[str, dict] = {}
        self.tasks: dict[str, asyncio.Task] = {}
        self._exec_lock = asyncio.Lock()
        for path in self.root.glob("*/job.json"):
            with suppress(OSError, ValueError):
                record = json.loads(path.read_text(encoding="utf-8"))
                if not isinstance(record.get("job_id"), str):
                    continue
                record.setdefault("task_id", record["job_id"])
                raw_state = str(record.get("state") or record.get("status") or "failed")
                set_status(record, _LEGACY_STATES.get(raw_state, raw_state))
                if isinstance(record.get("error"), str):
                    record["error"] = {"code": "job_failed", "message": record["error"], "limitations": []}
                if record["state"] in ("running", "starting", "queued"):
                    set_status(record, "failed")
                    record.setdefault("code", 4)
                    record["finished_at"] = record.get("finished_at") or now_iso()
                    record["error"] = {
                        "code": "agent_restarted",
                        "message": "node agent restarted before benchmark completed",
                        "limitations": ["agent_restarted"],
                    }
                    write_atomic_json(path, record)
                self.jobs[record["job_id"]] = record

    def has_active_jobs(self) -> bool:
        return any(r.get("state") in ("running", "starting", "queued") for r in self.jobs.values())

    def list(self) -> JSONRows:
        return [dict(self.jobs[key]) for key in sorted(self.jobs)]

    def progress(self, job_id: str) -> dict:
        record = dict(self._record(job_id))
        record["cancel_requested"] = (self.root / job_id / CANCEL_MARKER_FILENAME).exists()
        return record

    def speed_result(self, job_id: str) -> dict:
        self._record(job_id)
        result_file = self.root / job_id / "context_speed_result.json"
        if not result_file.is_file():
            raise ValueError("context_speed_result_not_ready")
        return json.loads(result_file.read_text(encoding="utf-8"))

    def _record(self, job_id: str) -> dict:
        try:
            return self.jobs[job_id]
        except KeyError as exc:
            raise ValueError("unknown job_id") from exc

    def _save(self, record: dict) -> None:
        write_atomic_json(self.root / record["job_id"] / "job.json", record)

    async def _emit_event(self, name: str, payload: dict) -> None:
        if self.event_sink is not None:
            await self.event_sink(name, dict(payload))

    def _allocate_job_dir(self, params: dict, *, reserved: set[str] | None = None) -> tuple[str, Path]:
        job_id = params.get("job_id") or uuid.uuid4().hex
        if not isinstance(job_id, str) or not job_id or job_id in self.jobs or job_id in (reserved or ()):
            raise ValueError("invalid or duplicate job_id")
        if any(ch not in SAFE_ID_CHARS for ch in job_id):
            raise ValueError("invalid job_id")
        job_dir = self.root / job_id
        job_dir.mkdir(parents=True, exist_ok=False)
        return job_id, job_dir

    def _endpoint_override(self, params: dict) -> dict | None:
        if params.get("service_id"):
            return self.supervisor.endpoint(params["service_id"])
        if params.get("endpoint_url") is not None:
            _validate_loopback(str(params["endpoint_url"]))
            return {"url": str(params["endpoint_url"]), "server_pid": params.get("server_pid")}
        return None

    def _default_running_endpoint(self) -> dict | None:
        list_fn = getattr(self.supervisor, "list", None)
        if not callable(list_fn):
            return None
        for record in list_fn():
            if record.get("status") == "running" and record.get("service_id"):
                with suppress(ValueError):
                    return self.supervisor.endpoint(record["service_id"])
        return None

    def _request(self, job_id: str, params: dict) -> CommandRequest:
        action = str(params.get("action") or "start").strip().lower()
        endpoint_override = self._endpoint_override(params)
        output_root = self.root / job_id / "results"
        if action in ("resume", "rerun") and params.get("from_run"):
            from_run = Path(str(params["from_run"]))
            binding_path = Path(str(params["service_binding_path"])) if params.get("service_binding_path") else None
            if action == "rerun":
                if endpoint_override is None or endpoint_override.get("server_pid") is None:
                    endpoint_override = self._default_running_endpoint()
                    if endpoint_override is None or endpoint_override.get("server_pid") is None:
                        raise ValueError("running service is required for remote rerun")
                if binding_path is None:
                    binding_path = _prepare_rerun_binding(self.root / job_id, from_run, endpoint_override)
            return CommandRequest(
                "resume" if action == "resume" else "run", from_run=from_run,
                endpoint_url=endpoint_override["url"] if endpoint_override else None,
                server_pid=endpoint_override.get("server_pid") if endpoint_override else None,
                service_binding_path=binding_path, output_root=output_root,
            )

        from inferyard.config.loader import load_config

        config_path = params.get("config") or params.get("config_path")
        if not isinstance(config_path, str):
            raise ValueError("job config path is required")
        loaded = load_config(config_path)
        config = loaded.config.to_dict()
        if endpoint_override is not None:
            endpoint = dict(endpoint_override)
        else:
            endpoint = dict(config["endpoint"])
            _validate_loopback(endpoint.get("url", ""))
        config["endpoint"].update({k: v for k, v in endpoint.items() if v is not None})
        config["output"]["root"] = str(output_root)
        loaded = type(loaded)(
            loaded.source, Document.parse("config", config), loaded.bundle,
            source_data=loaded.source_data, source_media_type=loaded.source_media_type,
            source_missing_reason=loaded.source_missing_reason,
        )
        frozen = params.get("frozen_plan")
        if frozen:
            _validate_frozen_plan(Path(frozen), endpoint_override)
        return CommandRequest("run", config=loaded, frozen_plan=Path(frozen) if frozen else None, output_root=output_root)

    async def start_request(self, params: dict) -> dict:
        action = str(params.get("action") or "start").strip().lower()
        if action == JOB_ACTION_CANDIDATE_RUN:
            return await self._start_candidate_run(params)
        if action == JOB_ACTION_CONTEXT_SPEED:
            return await self._start_context_speed(params)
        for list_key, item_key, allowed in (
            ("remote_run_paths", "from_run", action in ("resume", "rerun")),
            ("config_paths", "config_path", True),
        ):
            if allowed and isinstance(params.get(list_key), list):
                paths = params[list_key]
                if not paths:
                    raise ValueError(f"{list_key} must not be empty")
                base = {k: v for k, v in params.items() if k not in (list_key, "job_id")}
                return {"jobs": await self._start_many([{**base, item_key: p} for p in paths])}
        return await self.start(params)

    def _prepare(self, params: dict, *, reserved: set[str] | None = None) -> tuple[str, Path, CommandRequest]:
        job_id, job_dir = self._allocate_job_dir(params, reserved=reserved)
        try:
            return job_id, job_dir, self._request(job_id, params)
        except BaseException:
            shutil.rmtree(job_dir, ignore_errors=True)
            raise

    def _resolved_executor(self):
        if self.executor is not None:
            return self.executor
        from inferyard.application.execution import execute_async

        return execute_async

    async def _register_task(self, job_id: str, record: dict, make_coro, *, cleanup_dir: Path | None = None) -> dict:
        try:
            self.jobs[job_id] = record
            self._save(record)
            self.tasks[job_id] = asyncio.create_task(make_coro())
            await self._emit_event(EVENT_JOB_UPDATED, record)
            return dict(record)
        except BaseException:
            if (task := self.tasks.pop(job_id, None)) is not None:
                task.cancel()
                with suppress(asyncio.CancelledError):
                    await asyncio.gather(task, return_exceptions=True)
            if self.jobs.get(job_id) is record:
                self.jobs.pop(job_id, None)
            if cleanup_dir is not None:
                shutil.rmtree(cleanup_dir, ignore_errors=True)
            raise

    async def _start_candidate_run(self, params: dict) -> dict:
        from inferyard.node.job_orchestrator import (
            build_initial_candidate_record, run_candidate_job, validate_candidate_run_params,
        )

        spec = validate_candidate_run_params(params)
        job_id, job_dir = self._allocate_job_dir(params)
        record = build_initial_candidate_record(job_id, spec, queued=self._exec_lock.locked())
        return await self._register_task(
            job_id, record,
            lambda: run_candidate_job(
                state_dir=self.state_dir, job_dir=job_dir, spec=spec, record=record,
                supervisor=self.supervisor, executor=self._resolved_executor(),
                exec_lock=self._exec_lock, save_fn=self._save, event_fn=self._emit_event,
            ),
            cleanup_dir=job_dir,
        )

    async def _start_context_speed(self, params: dict) -> dict:
        from inferyard.node.job_context_speed import (
            build_initial_speed_record, run_context_speed_job, validate_context_speed_params,
        )

        spec = validate_context_speed_params(params)
        job_id, job_dir = self._allocate_job_dir(params)
        record = build_initial_speed_record(job_id, job_dir, spec, queued=self._exec_lock.locked())
        return await self._register_task(
            job_id, record,
            lambda: run_context_speed_job(
                job_dir=job_dir, spec=spec, record=record,
                supervisor=self.supervisor, executor=self._resolved_executor(),
                exec_lock=self._exec_lock, save_fn=self._save, event_fn=self._emit_event,
            ),
            cleanup_dir=job_dir,
        )

    async def _launch(self, job_id: str, job_dir: Path, request: CommandRequest) -> dict:
        record = {
            "job_id": job_id, "task_id": job_id, "status": "running", "state": "running",
            "code": None, "created_at": now_iso(), "finished_at": None,
            "evidence_dir": None, "run_path": None, "worker_pid": None,
            "worker_start_ticks": None, "forced_termination_reason": None,
        }
        return await self._register_task(
            job_id, record, lambda: self._execute(request, record), cleanup_dir=job_dir
        )

    async def _start_many(self, items: JSONRows) -> JSONRows:
        prepared: list[tuple[str, Path, CommandRequest]] = []
        reserved: set[str] = set()
        try:
            for item in items:
                entry = self._prepare(item, reserved=reserved)
                reserved.add(entry[0])
                prepared.append(entry)
        except BaseException:
            for _, job_dir, _ in prepared:
                shutil.rmtree(job_dir, ignore_errors=True)
            raise
        launched: JSONRows = []
        for idx, (job_id, job_dir, request) in enumerate(prepared):
            try:
                launched.append(await self._launch(job_id, job_dir, request))
            except BaseException:
                for _, remaining_dir, _ in prepared[idx + 1 :]:
                    shutil.rmtree(remaining_dir, ignore_errors=True)
                raise
        return launched

    async def start(self, params: dict) -> dict:
        job_id, job_dir, request = self._prepare(params)
        return await self._launch(job_id, job_dir, request)

    async def _execute(self, request: CommandRequest, record: dict) -> None:
        executor = self._resolved_executor()
        try:
            async with self._exec_lock:
                code, result = await executor(request)
            set_status(record, "done" if code == 0 else "cancelled" if code == 130 else "failed")
            record.update(
                code=code, finished_at=now_iso(), evidence_dir=result.evidence_dir,
                run_path=result.evidence_dir, run_id=result.run_id, result=asdict(result),
            )
        except asyncio.CancelledError:
            set_status(record, "cancelled")
            record.update(code=130, finished_at=now_iso())
        except Exception as exc:
            set_status(record, "failed")
            record.update(
                code=4, finished_at=now_iso(),
                error={"code": "job_failed", "message": str(exc) or type(exc).__name__, "limitations": []},
            )
        self._save(record)
        await self._emit_event(EVENT_JOB_UPDATED, record)

    async def cancel(
        self, job_id: str, *, force: bool = False, drain_timeout: float = 30, reason: str = "user_cancelled"
    ) -> dict:
        record, task = self._record(job_id), self.tasks.get(job_id)
        write_atomic_json(
            self.root / job_id / CANCEL_MARKER_FILENAME,
            {"schema_version": 1, "reason": reason, "force": force, "requested_at": now_iso()},
        )
        if task is None or task.done():
            record["cancel_requested"] = True
            self._save(record)
            return dict(record)
        task.cancel()
        wait_timeout = min(max(float(drain_timeout), 0.0), _FORCE_CANCEL_CLEANUP_TIMEOUT) if force else drain_timeout
        timed_out = False
        try:
            await asyncio.wait_for(asyncio.shield(task), timeout=wait_timeout)
        except TimeoutError:
            timed_out = True
        except asyncio.CancelledError:
            pass
        if timed_out:
            task.cancel()
        if force:
            record["forced_termination_reason"] = "forced_cancel"
        elif timed_out:
            record["forced_termination_reason"] = "cooperative_drain_timeout"
        if force or timed_out or (task.done() and record["state"] in ("running", "starting", "queued")):
            set_status(record, "cancelled")
            record.update(code=130, finished_at=record.get("finished_at") or now_iso())
        record.update(cancel_requested=True, cancel_completed_at=time.time())
        self._save(record)
        await self._emit_event(EVENT_JOB_UPDATED, record)
        return dict(record)

    async def close(self) -> None:
        for task in self.tasks.values():
            task.cancel()
        await asyncio.gather(*self.tasks.values(), return_exceptions=True)
