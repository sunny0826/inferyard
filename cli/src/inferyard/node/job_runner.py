"""Remote benchmark jobs using the existing runner, HostLock and cancellation finalization."""

from __future__ import annotations

import asyncio
import json
import os
import time
import uuid
from dataclasses import asdict
from datetime import UTC, datetime
from pathlib import Path

from inferyard.application.types import CommandRequest
from inferyard.contracts.node_protocol import (
    CANCEL_MARKER_FILENAME,
    EVENT_JOB_UPDATED,
    JOB_ACTION_CANDIDATE_RUN,
    JOB_ACTION_CONTEXT_SPEED,
)
from inferyard.contracts.validation import Document
from inferyard.node.job_binding import (
    prepare_rerun_binding,
    validate_frozen_plan,
    validate_loopback,
)


def _timestamp() -> str:
    return datetime.now(UTC).isoformat()


def _write_json(path: Path, value: dict) -> None:
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_text(json.dumps(value, indent=2) + "\n", encoding="utf-8")
    os.replace(temporary, path)


def _set_state(record: dict, state: str) -> None:
    record["state"] = state
    record["status"] = state


class JobRunner:
    def __init__(self, state_dir: Path, supervisor, *, event_sink=None, executor=None):
        self.state_dir = state_dir
        self.root = state_dir / "jobs"
        self.root.mkdir(parents=True, exist_ok=True)
        self.supervisor = supervisor
        self.event_sink = event_sink
        self.executor = executor
        self.jobs: dict[str, dict] = {}
        self.tasks: dict[str, asyncio.Task] = {}
        self._exec_lock = asyncio.Lock()
        for path in self.root.glob("*/job.json"):
            try:
                record = json.loads(path.read_text(encoding="utf-8"))
                if isinstance(record.get("job_id"), str):
                    record.setdefault("task_id", record["job_id"])
                    raw_state = str(record.get("state") or record.get("status") or "failed")
                    normalized = {
                        "finished": "done",
                        "error": "failed",
                        "blocked": "failed",
                        "interrupted": "failed",
                    }.get(raw_state, raw_state)
                    _set_state(record, normalized)
                    if isinstance(record.get("error"), str):
                        record["error"] = {
                            "code": "job_failed",
                            "message": record["error"],
                            "limitations": [],
                        }
                    if record["state"] in ("running", "starting", "queued"):
                        _set_state(record, "failed")
                        record.setdefault("code", 4)
                        record["finished_at"] = record.get("finished_at") or _timestamp()
                        record["error"] = {
                            "code": "agent_restarted",
                            "message": "node agent restarted before benchmark completed",
                            "limitations": ["agent_restarted"],
                        }
                        _write_json(path, record)
                    self.jobs[record["job_id"]] = record
            except (OSError, ValueError):
                continue

    def has_active_jobs(self) -> bool:
        return any(
            record.get("state") in ("running", "starting", "queued")
            for record in self.jobs.values()
        )

    def list(self) -> list[dict]:
        return [dict(self.jobs[key]) for key in sorted(self.jobs)]

    def progress(self, job_id: str) -> dict:
        record = dict(self._record(job_id))
        marker = self.root / job_id / CANCEL_MARKER_FILENAME
        record["cancel_requested"] = marker.exists()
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
        _write_json(self.root / record["job_id"] / "job.json", record)

    async def _event(self, record: dict) -> None:
        if self.event_sink is not None:
            await self.event_sink(EVENT_JOB_UPDATED, dict(record))

    async def _emit_event(self, name: str, payload: dict) -> None:
        if self.event_sink is not None:
            await self.event_sink(name, dict(payload))

    def _allocate_job_dir(self, params: dict, *, reserved: set[str] | None = None) -> tuple[str, Path]:
        job_id = params.get("job_id") or uuid.uuid4().hex
        taken = reserved or set()
        if not isinstance(job_id, str) or not job_id or job_id in self.jobs or job_id in taken:
            raise ValueError("invalid or duplicate job_id")
        allowed = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"
        if any(character not in allowed for character in job_id):
            raise ValueError("invalid job_id")
        job_dir = self.root / job_id
        job_dir.mkdir(parents=True, exist_ok=False)
        return job_id, job_dir

    def _endpoint_override(self, params: dict) -> dict | None:
        service_id = params.get("service_id")
        if service_id:
            return self.supervisor.endpoint(service_id)
        endpoint_url = params.get("endpoint_url")
        if endpoint_url is not None:
            validate_loopback(str(endpoint_url))
            return {
                "url": str(endpoint_url),
                "server_pid": params.get("server_pid"),
            }
        return None

    def _default_running_endpoint(self) -> dict | None:
        list_fn = getattr(self.supervisor, "list", None)
        if not callable(list_fn):
            return None
        for record in list_fn():
            if record.get("status") == "running" and record.get("service_id"):
                try:
                    return self.supervisor.endpoint(record["service_id"])
                except ValueError:
                    continue
        return None

    def _request(self, job_id: str, params: dict) -> CommandRequest:
        action = str(params.get("action") or "start").strip().lower()
        endpoint_override = self._endpoint_override(params)
        output_root = self.root / job_id / "results"
        if action in ("resume", "rerun") and params.get("from_run"):
            from_run = Path(str(params["from_run"]))
            command = "resume" if action == "resume" else "run"
            binding_path = (
                Path(str(params["service_binding_path"]))
                if params.get("service_binding_path")
                else None
            )
            if action == "rerun":
                if endpoint_override is None or endpoint_override.get("server_pid") is None:
                    endpoint_override = self._default_running_endpoint()
                    if endpoint_override is None or endpoint_override.get("server_pid") is None:
                        raise ValueError("running service is required for remote rerun")
                if binding_path is None:
                    binding_path = prepare_rerun_binding(
                        self.root / job_id, from_run, endpoint_override, _write_json
                    )
            return CommandRequest(
                command,
                from_run=from_run,
                endpoint_url=endpoint_override["url"] if endpoint_override else None,
                server_pid=endpoint_override.get("server_pid") if endpoint_override else None,
                service_binding_path=binding_path,
                output_root=output_root,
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
            validate_loopback(endpoint.get("url", ""))
        config["endpoint"].update({k: v for k, v in endpoint.items() if v is not None})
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
            validate_frozen_plan(Path(frozen), endpoint_override)
        return CommandRequest(
            "run",
            config=loaded,
            frozen_plan=Path(frozen) if frozen else None,
            output_root=output_root,
        )

    async def start_request(self, params: dict) -> dict:
        action = str(params.get("action") or "start").strip().lower()
        if action == JOB_ACTION_CANDIDATE_RUN:
            return await self._start_candidate_run(params)
        if action == JOB_ACTION_CONTEXT_SPEED:
            return await self._start_context_speed(params)
        if action in ("resume", "rerun") and isinstance(params.get("remote_run_paths"), list):
            paths = params["remote_run_paths"]
            if not paths:
                raise ValueError("remote_run_paths must not be empty")
            items = [
                {
                    **{k: v for k, v in params.items() if k not in ("remote_run_paths", "job_id")},
                    "from_run": run_path,
                }
                for run_path in paths
            ]
            return {"jobs": await self._start_many(items)}
        if isinstance(params.get("config_paths"), list):
            paths = params["config_paths"]
            if not paths:
                raise ValueError("config_paths must not be empty")
            items = [
                {
                    **{k: v for k, v in params.items() if k not in ("config_paths", "job_id")},
                    "config_path": config_path,
                }
                for config_path in paths
            ]
            return {"jobs": await self._start_many(items)}
        return await self.start(params)

    def _prepare(
        self, params: dict, *, reserved: set[str] | None = None
    ) -> tuple[str, Path, CommandRequest]:
        import shutil

        job_id, job_dir = self._allocate_job_dir(params, reserved=reserved)
        try:
            request = self._request(job_id, params)
        except BaseException:
            shutil.rmtree(job_dir, ignore_errors=True)
            raise
        return job_id, job_dir, request

    def _resolved_executor(self):
        if self.executor is not None:
            return self.executor
        from inferyard.application.execution import execute_async

        return execute_async

    async def _launch_custom(self, job_id: str, job_dir: Path, record: dict, make_coro) -> dict:
        import shutil

        try:
            self.jobs[job_id] = record
            self._save(record)
            self.tasks[job_id] = asyncio.create_task(make_coro())
            await self._event(record)
            return dict(record)
        except BaseException:
            self.jobs.pop(job_id, None)
            shutil.rmtree(job_dir, ignore_errors=True)
            raise

    async def _start_candidate_run(self, params: dict) -> dict:
        from inferyard.node.job_orchestrator import (
            build_initial_candidate_record,
            run_candidate_job,
            validate_candidate_run_params,
        )

        spec = validate_candidate_run_params(params)
        job_id, job_dir = self._allocate_job_dir(params)
        record = build_initial_candidate_record(job_id, spec, queued=self._exec_lock.locked())
        return await self._launch_custom(
            job_id,
            job_dir,
            record,
            lambda: run_candidate_job(
                state_dir=self.state_dir,
                job_dir=job_dir,
                spec=spec,
                record=record,
                supervisor=self.supervisor,
                executor=self._resolved_executor(),
                exec_lock=self._exec_lock,
                save_fn=self._save,
                event_fn=self._emit_event,
            ),
        )

    async def _start_context_speed(self, params: dict) -> dict:
        from inferyard.node.job_context_speed import (
            build_initial_speed_record,
            run_context_speed_job,
            validate_context_speed_params,
        )

        spec = validate_context_speed_params(params)
        job_id, job_dir = self._allocate_job_dir(params)
        record = build_initial_speed_record(
            job_id, job_dir, spec, queued=self._exec_lock.locked()
        )
        return await self._launch_custom(
            job_id,
            job_dir,
            record,
            lambda: run_context_speed_job(
                job_dir=job_dir,
                spec=spec,
                record=record,
                supervisor=self.supervisor,
                executor=self._resolved_executor(),
                exec_lock=self._exec_lock,
                save_fn=self._save,
                event_fn=self._emit_event,
            ),
        )

    async def _launch(self, job_id: str, request: CommandRequest) -> dict:
        record = {
            "job_id": job_id,
            "task_id": job_id,
            "status": "running",
            "state": "running",
            "code": None,
            "created_at": _timestamp(),
            "finished_at": None,
            "evidence_dir": None,
            "run_path": None,
            "worker_pid": None,
            "worker_start_ticks": None,
            "forced_termination_reason": None,
        }
        self.jobs[job_id] = record
        self._save(record)
        self.tasks[job_id] = asyncio.create_task(self._execute(request, record))
        await self._event(record)
        return dict(record)

    async def _start_many(self, items: list[dict]) -> list[dict]:
        import shutil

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
        return [await self._launch(job_id, request) for job_id, _, request in prepared]

    async def start(self, params: dict) -> dict:
        job_id, _, request = self._prepare(params)
        return await self._launch(job_id, request)

    async def _execute(self, request: CommandRequest, record: dict) -> None:
        if self.executor is None:
            from inferyard.application.execution import execute_async

            executor = execute_async
        else:
            executor = self.executor
        try:
            async with self._exec_lock:
                code, result = await executor(request)
            final_state = "done" if code == 0 else "cancelled" if code == 130 else "failed"
            _set_state(record, final_state)
            record.update(
                code=code,
                finished_at=_timestamp(),
                evidence_dir=result.evidence_dir,
                run_path=result.evidence_dir,
                run_id=result.run_id,
                result=asdict(result),
            )
        except asyncio.CancelledError:
            _set_state(record, "cancelled")
            record.update(code=130, finished_at=_timestamp())
        except Exception as exc:
            _set_state(record, "failed")
            record.update(
                code=4,
                finished_at=_timestamp(),
                error={
                    "code": "job_failed",
                    "message": str(exc) or type(exc).__name__,
                    "limitations": [],
                },
            )
        self._save(record)
        await self._event(record)

    async def cancel(
        self,
        job_id: str,
        *,
        force: bool = False,
        drain_timeout: float = 30,
        reason: str = "user_cancelled",
    ) -> dict:
        record = self._record(job_id)
        task = self.tasks.get(job_id)
        marker = self.root / job_id / CANCEL_MARKER_FILENAME
        _write_json(
            marker,
            {
                "schema_version": 1,
                "reason": reason,
                "force": force,
                "requested_at": _timestamp(),
            },
        )
        if task is None or task.done():
            record["cancel_requested"] = True
            self._save(record)
            return dict(record)
        task.cancel()
        timed_out = force
        if not force:
            try:
                await asyncio.wait_for(asyncio.shield(task), timeout=drain_timeout)
            except TimeoutError:
                timed_out = True
            except asyncio.CancelledError:
                pass
        if task.done() and record["state"] == "running":
            _set_state(record, "cancelled")
            record.update(code=130, finished_at=_timestamp())
        if timed_out:
            task.cancel()
            record["forced_termination_reason"] = "cooperative_drain_timeout"
            _set_state(record, "cancelled")
            record.update(code=130, finished_at=_timestamp())
        record["cancel_requested"] = True
        record["cancel_completed_at"] = time.time()
        self._save(record)
        await self._event(record)
        return dict(record)

    async def close(self) -> None:
        for task in self.tasks.values():
            task.cancel()
        await asyncio.gather(*self.tasks.values(), return_exceptions=True)
