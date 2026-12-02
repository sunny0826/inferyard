"""Managed loopback engine processes with identity checks and no crash restart."""

from __future__ import annotations

import asyncio
import json
import os
import re
import shutil
import uuid
from datetime import UTC, datetime
from pathlib import Path
from urllib.parse import urlsplit

import psutil

from inferyard.contracts.node_protocol import EVENT_SERVICE_EXITED, EVENT_SERVICE_UPDATED
from inferyard.errors import PreflightError
from inferyard.node.diagnostics import sanitized_log_lines
from inferyard.node.service_probe import (
    DEFAULT_MEMORY_INTERVAL, DEFAULT_PROBE_INTERVAL, DEFAULT_READY_TIMEOUT,
    MEMORY_DELTA_THRESHOLD, allocate_port, apply_service_params, display_command,
    is_port_available, log_tail, prepare_service_plan, probe_served_model_once,
    sample_process_tree_memory, sanitize_extra_args, terminate_tree, wait_for_service_ready,
)
from inferyard.platforms.identity import process_start_ticks

_SERVICE_ID = re.compile(r"^[A-Za-z0-9._-]{1,128}$")


def _timestamp() -> str:
    return datetime.now(UTC).isoformat()


def _set_status(record: dict, status: str) -> None:
    record["state"] = status
    record["status"] = status


def _process_matches(record: dict) -> bool:
    pid, ticks = record.get("pid"), record.get("start_ticks")
    if type(pid) is not int or type(ticks) is not int:
        return False
    try:
        return process_start_ticks(pid) == ticks
    except (OSError, PreflightError, psutil.Error):
        return False


class ServiceSupervisor:
    def __init__(
        self, state_dir: Path, *, allowed_ports=(), event_sink=None,
        ready_timeout: float = DEFAULT_READY_TIMEOUT,
        probe_interval: float = DEFAULT_PROBE_INTERVAL,
        memory_interval: float = DEFAULT_MEMORY_INTERVAL,
    ):
        self.root = state_dir / "services"
        self.root.mkdir(parents=True, exist_ok=True)
        self.allowed_ports = {int(port) for port in allowed_ports}
        self.event_sink = event_sink
        self.ready_timeout, self.probe_interval, self.memory_interval = (
            float(ready_timeout), float(probe_interval), float(memory_interval)
        )
        self.services: dict[str, dict] = {}
        self.processes: dict[str, asyncio.subprocess.Process] = {}
        self.monitors: dict[str, asyncio.Task] = {}
        self.probes: dict[str, asyncio.Task] = {}
        self._timing_out: set[str] = set()
        self._stopping: set[str] = set()
        self._reserved_ports: set[int] = set()
        self._load_receipts()
        self.ensure_adopted_monitors()

    def ensure_adopted_monitors(self) -> None:
        """Start background probe/sampling tasks for surviving adopted services when loop is active."""
        try:
            loop = asyncio.get_running_loop()
        except RuntimeError:
            return
        for sid, record in list(self.services.items()):
            if record.get("status") == "stopping" and sid not in self._stopping and not _process_matches(record):
                _set_status(record, "stopped")
                record.update(crashed=False, finished_at=record.get("finished_at") or _timestamp())
                self._save(record)
                continue
            if sid in self.processes or sid in self.probes:
                continue
            if record.get("status") not in ("starting", "running"):
                continue
            if not _process_matches(record):
                self._mark_exited(record)
                continue
            self.probes[sid] = loop.create_task(self._watch_adopted(sid))

    def _load_receipts(self) -> None:
        for path in self.root.glob("*/receipt.json"):
            try:
                record = json.loads(path.read_text(encoding="utf-8"))
                if not isinstance(record.get("service_id"), str):
                    continue
                record.setdefault("state", record.get("status"))
                if record.get("status") == "stopping" and not _process_matches(record):
                    _set_status(record, "stopped")
                    record.update(crashed=False, finished_at=record.get("finished_at") or _timestamp())
                    self._save(record)
                elif record.get("status") in ("starting", "running") and not _process_matches(record):
                    self._mark_exited(record)
                self.services[record["service_id"]] = record
            except (OSError, ValueError):
                continue

    def _mark_exited(self, record: dict) -> None:
        self._finalize_exited(record.get("service_id"), record)

    def _save(self, record: dict) -> None:
        path = self.root / record["service_id"] / "receipt.json"
        temporary = path.with_suffix(".tmp")
        temporary.write_text(json.dumps(record, indent=2) + "\n", encoding="utf-8")
        os.replace(temporary, path)

    async def _event(self, name: str, record: dict) -> None:
        if self.event_sink is not None:
            await self.event_sink(name, dict(record))

    def _record(self, service_id: str) -> dict:
        if service_id not in self.services:
            raise ValueError("unknown service_id")
        return self.services[service_id]

    def list(self) -> list[dict]:
        self.ensure_adopted_monitors()
        return [dict(self.services[key]) for key in sorted(self.services)]

    def allows_port(self, port: int, service_id: str | None = None) -> bool:
        if type(port) is not int or not 1 <= port <= 65535:
            return False
        if port in self.allowed_ports:
            return True
        record = self.services.get(service_id or "")
        if not record or record.get("port") != port or record.get("status") != "running":
            return False
        if not _process_matches(record):
            self._mark_exited(record)
            return False
        return True

    def endpoint(self, service_id: str) -> dict:
        record = self._record(service_id)
        if record.get("status") != "running":
            raise ValueError("service_not_running")
        return {
            "url": f"http://127.0.0.1:{record['port']}",
            "server_pid": record["pid"],
            "process_start_ticks": record["start_ticks"],
        }

    def _prepare_plan(self, params: dict, service_dir: Path, port: int) -> dict:
        return prepare_service_plan(params, service_dir, port)

    def _active_ports(self) -> set[int]:
        return {
            rec["port"]
            for rec in self.services.values()
            if isinstance(rec.get("port"), int)
            and rec.get("status") in ("starting", "running", "stopping")
        } | self._reserved_ports

    async def start(self, params: dict) -> dict:
        service_id = params.get("service_id") or uuid.uuid4().hex
        if not _SERVICE_ID.fullmatch(service_id) or service_id in self.services:
            raise ValueError("invalid or duplicate service_id")
        if "lan_access" in params and not isinstance(params["lan_access"], bool):
            raise ValueError("invalid_lan_access")
        lan_access = bool(params.get("lan_access", False))
        gpu_layers, threads = params.get("gpu_layers"), params.get("threads")
        extra_args = sanitize_extra_args(params.get("extra_args"), lan_access=lan_access)
        ready_timeout = params.get("ready_timeout")
        if ready_timeout is not None and (type(ready_timeout) not in (int, float) or ready_timeout <= 0):
            raise ValueError("invalid_ready_timeout")
        timeout_sec = self.ready_timeout if ready_timeout is None else float(ready_timeout)

        service_dir = self.root / service_id
        service_dir.mkdir(parents=True, exist_ok=False)
        reserved_port: int | None = None
        try:
            plan = None
            if params.get("serve_plan"):
                plan = json.loads(Path(params["serve_plan"]).read_text(encoding="utf-8"))
            elif isinstance(params.get("plan"), dict):
                plan = params["plan"]
            active_ports = self._active_ports()
            port = params.get("port")
            if port in (None, 0) and plan is not None:
                port = urlsplit(plan.get("endpoint", "")).port
            if port in (None, 0):
                port = allocate_port(reserved=active_ports, lan_access=lan_access)
            if type(port) is not int or not 1 <= port <= 65535:
                raise ValueError("invalid service port")
            if port in active_ports or not is_port_available(port, lan_access=lan_access):
                raise ValueError("service_port_in_use")
            self._reserved_ports.add(port)
            reserved_port = port
            if plan is None:
                plan = self._prepare_plan(params, service_dir, port)
            argv = plan.get("argv")
            if not isinstance(argv, list) or not argv or any(not isinstance(x, str) for x in argv):
                raise ValueError("serve plan has invalid argv")
            plan_port = urlsplit(plan.get("endpoint", "")).port
            if plan_port not in (None, port):
                raise ValueError("serve plan port mismatch")
            family = str(plan.get("family") or params.get("engine_family") or "")
            argv, endpoint_url = apply_service_params(
                argv, family=family, lan_access=lan_access, gpu_layers=gpu_layers,
                threads=threads, extra_args=extra_args, port=port, service_dir=service_dir,
            )
        except BaseException:
            if reserved_port is not None:
                self._reserved_ports.discard(reserved_port)
            shutil.rmtree(service_dir, ignore_errors=True)
            raise

        log_path = service_dir / "engine.log"
        environment = os.environ.copy()
        environment.update(plan.get("environment") or {})
        process = None
        try:
            with log_path.open("ab") as output:
                process = await asyncio.create_subprocess_exec(
                    *argv,
                    cwd=plan.get("working_directory") or None,
                    env=environment,
                    stdin=asyncio.subprocess.DEVNULL,
                    stdout=output,
                    stderr=asyncio.subprocess.STDOUT,
                    start_new_session=os.name != "nt",
                    creationflags=(0x00000200 | 0x08000000) if os.name == "nt" else 0,
                )
            try:
                start_ticks = process_start_ticks(process.pid)
            except PreflightError as exc:
                if str(exc) != "service_process_unavailable":
                    raise
                start_ticks = None
        except BaseException:
            if process is not None and process.returncode is None:
                try:
                    process.kill()
                except ProcessLookupError:
                    pass
            self._reserved_ports.discard(port)
            shutil.rmtree(service_dir, ignore_errors=True)
            raise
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
            "service_id": service_id, "pid": process.pid, "start_ticks": start_ticks,
            "port": port, "requested_port": req_port if type(req_port) is int and req_port > 0 else 0,
            "log_path": str(log_path), "started_at": _timestamp(),
            "finished_at": None, "endpoint_url": endpoint_url, "endpoint": endpoint_url,
            "model": model_val, "model_name": str(params.get("model_name") or ""),
            "engine": engine, "engine_name": str(params.get("engine_name") or ""),
            "engine_path": str(engine_path) if engine_path else "",
            "family": plan.get("family") or engine, "adapter": plan.get("adapter"),
            "context_size": plan.get("context_size") or params.get("context_size"),
            "lan_access": lan_access, "gpu_layers": gpu_layers, "threads": threads,
            "extra_args": list(extra_args), "command": display_command(argv),
            "ready_timeout": timeout_sec,
            "served_model": "", "memory_bytes": None, "exit_code": None,
            "crashed": False, "forced_termination_reason": None,
        }
        _set_status(record, "starting" if start_ticks is not None else "exited")
        self.services[service_id] = record
        self._reserved_ports.discard(port)
        self.processes[service_id] = process
        if start_ticks is None:
            record["exit_code"] = await process.wait()
            self._finalize_exited(service_id, record)
        else:
            self.monitors[service_id] = asyncio.create_task(self._monitor(service_id))
            self.probes[service_id] = asyncio.create_task(
                self._probe_and_sample(service_id, timeout_sec)
            )
            self._save(record)
        await self._event(EVENT_SERVICE_UPDATED if start_ticks is not None else EVENT_SERVICE_EXITED, record)
        return dict(record)

    def _finalize_exited(
        self, service_id: str | None, record: dict, *, error: str | None = None
    ) -> None:
        was_running = record.get("status") == "running"
        _set_status(record, "exited")
        record["crashed"] = True
        if error:
            record["error"] = error
        elif not record.get("error"):
            record["error"] = "engine_exited" if was_running else "engine_start_failed"
        record["finished_at"] = _timestamp()
        proc = self.processes.get(service_id or "")
        if proc is not None and proc.returncode is not None:
            record["exit_code"] = proc.returncode
        log_path = Path(record.get("log_path") or self.root / record["service_id"] / "engine.log")
        record["log_tail"] = sanitized_log_lines(log_path)
        self._save(record)

    async def _sample_running_loop(self, service_id: str, is_alive_fn) -> None:
        record = self.services[service_id]
        last_pushed = record.get("memory_bytes")
        while record.get("status") == "running" and is_alive_fn():
            await asyncio.sleep(self.memory_interval)
            if record.get("status") != "running" or not is_alive_fn():
                break
            changed = False
            if not record.get("served_model"):
                served = await asyncio.to_thread(probe_served_model_once, record["port"])
                if served and record.get("status") == "running":
                    record["served_model"] = served
                    changed = True
            mem = await asyncio.to_thread(
                sample_process_tree_memory, record["pid"], record["start_ticks"]
            )
            if mem is None:
                if not is_alive_fn():
                    break
            else:
                record["memory_bytes"] = mem
                if last_pushed is None or abs(mem - last_pushed) >= MEMORY_DELTA_THRESHOLD:
                    last_pushed = mem
                    changed = True
            if changed:
                self._save(record)
                await self._event(EVENT_SERVICE_UPDATED, record)

    async def _run_lifecycle_probe(
        self, service_id: str, ready_timeout: float, is_alive_fn, *, adopted: bool = False
    ) -> None:
        record = self.services[service_id]
        try:
            if record.get("status") == "starting":
                ready, served_model, reason = await wait_for_service_ready(
                    record["port"],
                    is_alive=lambda: record.get("status") == "starting" and is_alive_fn(),
                    timeout=ready_timeout,
                    interval=self.probe_interval,
                )
                if not ready:
                    if record.get("status") == "starting" and (reason == "timeout" or adopted):
                        if reason == "timeout":
                            self._timing_out.add(service_id)
                            try:
                                await asyncio.to_thread(
                                    terminate_tree,
                                    record["pid"],
                                    record["start_ticks"],
                                    graceful_timeout=2,
                                )
                            finally:
                                self._timing_out.discard(service_id)
                            if record.get("status") in ("stopping", "stopped"):
                                return
                        self._finalize_exited(
                            service_id, record, error="startup_timeout" if reason == "timeout" else None
                        )
                        await self._event(EVENT_SERVICE_EXITED, record)
                    return
                if record.get("status") != "starting":
                    return
                if not is_alive_fn():
                    if adopted:
                        self._mark_exited(record)
                        await self._event(EVENT_SERVICE_EXITED, record)
                    return
                _set_status(record, "running")
                if served_model:
                    record["served_model"] = served_model
                mem = await asyncio.to_thread(
                    sample_process_tree_memory, record["pid"], record["start_ticks"]
                )
                if mem is not None:
                    record["memory_bytes"] = mem
                self._save(record)
                await self._event(EVENT_SERVICE_UPDATED, record)

            await self._sample_running_loop(service_id, is_alive_fn)
            if adopted and record.get("status") == "running" and not is_alive_fn():
                self._mark_exited(record)
                await self._event(EVENT_SERVICE_EXITED, record)
        finally:
            self.probes.pop(service_id, None)

    async def _probe_and_sample(self, service_id: str, ready_timeout: float) -> None:
        process = self.processes[service_id]
        await self._run_lifecycle_probe(
            service_id, ready_timeout, lambda: process.returncode is None, adopted=False
        )

    async def _watch_adopted(self, service_id: str) -> None:
        record = self.services[service_id]
        total_timeout = float(record.get("ready_timeout") or self.ready_timeout)
        elapsed = 0.0
        started_raw = record.get("started_at")
        if isinstance(started_raw, str) and started_raw:
            try:
                elapsed = max(0.0, (datetime.now(UTC) - datetime.fromisoformat(started_raw)).total_seconds())
            except ValueError:
                elapsed = 0.0
        remaining = max(0.05, total_timeout - elapsed)
        await self._run_lifecycle_probe(
            service_id, remaining, lambda: _process_matches(record), adopted=True
        )

    async def _monitor(self, service_id: str) -> None:
        process = self.processes[service_id]
        exit_code = await process.wait()
        record = self.services[service_id]
        if (
            service_id in self._timing_out
            or service_id in self._stopping
            or record["status"] in ("exited", "stopped")
        ):
            record["exit_code"] = exit_code
            self._save(record)
            return
        probe = self.probes.pop(service_id, None)
        if probe is not None and not probe.done():
            probe.cancel()
        record["exit_code"] = exit_code
        if record["status"] == "stopping":
            _set_status(record, "stopped")
            tail_lines = sanitized_log_lines(Path(record["log_path"]))
            record.update(log_tail=tail_lines, crashed=False, finished_at=_timestamp())
            self._save(record)
            await self._event(EVENT_SERVICE_UPDATED, record)
            return
        self._finalize_exited(service_id, record)
        await self._event(EVENT_SERVICE_EXITED, record)

    async def stop(self, service_id: str, *, timeout: float = 5) -> dict:
        record = self._record(service_id)
        _set_status(record, "stopping")
        self._save(record)
        probe = self.probes.pop(service_id, None)
        if probe is not None and not probe.done():
            probe.cancel()
        self._stopping.add(service_id)
        cleanup = asyncio.create_task(
            asyncio.to_thread(
                terminate_tree, record["pid"], record["start_ticks"], graceful_timeout=timeout
            )
        )
        cleanup.add_done_callback(lambda _: self._stopping.discard(service_id))
        reason = await asyncio.shield(cleanup)
        record["forced_termination_reason"] = reason
        process = self.processes.get(service_id)
        if process is not None and process.returncode is None:
            try:
                await asyncio.wait_for(process.wait(), timeout=3)
            except TimeoutError:
                record["forced_termination_reason"] = reason or "stop_wait_timeout"
                self._save(record)
                raise RuntimeError("service_stop_timeout") from None
        elif process is None and _process_matches(record):
            record["forced_termination_reason"] = reason or "stop_wait_timeout"
            self._save(record)
            raise RuntimeError("service_stop_timeout")
        _set_status(record, "stopped")
        record.update(
            exit_code=process.returncode if process is not None else None,
            log_tail=sanitized_log_lines(Path(record["log_path"])),
            crashed=False,
            finished_at=_timestamp(),
        )
        self._save(record)
        await self._event(EVENT_SERVICE_UPDATED, record)
        return dict(record)

    def logs(self, service_id: str, *, limit: int = 65536, max_lines: int | None = None) -> dict:
        record = self._record(service_id)
        text = log_tail(Path(record["log_path"]), min(max(limit, 1), 1024 * 1024))
        if max_lines and max_lines > 0:
            text = "\n".join(text.splitlines()[-max_lines:])
        return {"service_id": service_id, "logs": text}

    async def close(self) -> None:
        tasks = [*self.probes.values(), *self.monitors.values()]
        for task in tasks:
            task.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)
