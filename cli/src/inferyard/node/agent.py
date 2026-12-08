"""Resident mTLS node control loop with reconnect, RPC and on-demand tunnels."""

from __future__ import annotations

import asyncio
import subprocess
import sys
from contextlib import suppress
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard._io import atomic_write_json
from inferyard.contracts import node_protocol as protocol
from inferyard.node._common import read_json_dict
from inferyard.node.autostart import AutostartManager
from inferyard.node.credentials import load_config
from inferyard.node.diagnostics import format_connect_failure, sanitize_text
from inferyard.node.download_manager import NodeDownloadManager
from inferyard.node.job_runner import JobRunner
from inferyard.node.join import node_hello, normalize_hubs, parse_hub
from inferyard.node.rpc import OWNED_UPGRADE, NodeRPC, RPCError
from inferyard.node.runtime_migrate import MIGRATION_FILENAME, is_migration_committed
from inferyard.node.service_supervisor import ServiceSupervisor
from inferyard.node.tls import control_context
from inferyard.node.tunnel import open_tunnel
from inferyard.node.workspace_root import load_workspaces

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

UPGRADE_REPLY_TIMEOUT = 10.0
CONNECT_TIMEOUT = 15.0
READ_TIMEOUT = 90.0
MIGRATION_TUNNEL_DRAIN_TIMEOUT: float | None = None


def _err_response(request_id, code: str, message: str) -> dict:
    return {"id": request_id, "ok": False, "error": {"code": code, "message": message}}


class NodeAgent:
    def __init__(
        self,
        state_dir: Path,
        *,
        hubs: list[str] | tuple[str, ...] | str | None = None,
        autostart: AutostartManager | None = None,
    ) -> None:
        resolved_dir = state_dir.expanduser().resolve()
        self.state_dir = resolved_dir
        self.autostart = autostart
        self.config = load_config(resolved_dir)
        self.hubs = normalize_hubs(hubs or self.config["hub_addrs"])
        self.writer: asyncio.StreamWriter | None = None
        self.write_lock = asyncio.Lock()
        self.pending_events: asyncio.Queue[JSONRecord] = asyncio.Queue(maxsize=1024)
        self._unsent_event: JSONRecord | None = None
        self.connect_timeout = CONNECT_TIMEOUT
        self.read_timeout = READ_TIMEOUT
        self.supervisor = ServiceSupervisor(
            resolved_dir,
            allowed_ports=self.config.get("allowed_tunnel_ports", ()),
            event_sink=self.queue_event,
        )
        self.jobs = JobRunner(resolved_dir, self.supervisor, event_sink=self.queue_event)
        self.downloads = NodeDownloadManager(
            resolved_dir,
            load_workspaces(resolved_dir)[0],
            self.queue_event,
            supervisor=self.supervisor,
            jobs=self.jobs,
        )
        self.rpc = NodeRPC(resolved_dir, self.supervisor, self.jobs, downloads=self.downloads)
        self.tasks: set[asyncio.Task[None]] = set()
        self.tunnels: set[asyncio.Task[None]] = set()
        self.stopping = False
        self.migration_committed = False
        self.tunnel_drain_timeout: float | None = MIGRATION_TUNNEL_DRAIN_TIMEOUT
        self._handoff_finalized = False
        self.wake = asyncio.Event()

    def _track(self, coroutine, *, tunnel: bool = False) -> asyncio.Task:
        task = asyncio.create_task(coroutine)
        target = self.tunnels if tunnel else self.tasks
        target.add(task)

        def _on_done(done: asyncio.Task) -> None:
            target.discard(done)
            if done.cancelled():
                return
            if (exc := done.exception()) is not None:
                kind = "tunnel" if tunnel else "task"
                detail = sanitize_text(str(exc), limit=256, single_line=True)
                msg = f"{type(exc).__name__}: {detail}" if detail else type(exc).__name__
                print(f"node agent: background {kind} failed ({msg})", file=sys.stderr)

        task.add_done_callback(_on_done)
        return task

    async def queue_event(self, event: str, data: dict) -> None:
        frame = {"event": event, "data": data}
        if self.writer is not None:
            with suppress(ConnectionError, OSError):
                await self._send(frame)
                return
        if self.pending_events.full():
            self.pending_events.get_nowait()
        self.pending_events.put_nowait(frame)

    async def _send(self, frame: dict) -> None:
        async with self.write_lock:
            if self.writer is None:
                raise ConnectionError("control connection is not active")
            self.writer.write(protocol.encode_ndjson_frame(frame))
            await self.writer.drain()

    def _hello(self) -> dict:
        return {"event": protocol.EVENT_HELLO, "data": node_hello(self.config, self.state_dir)}

    async def run_once(self, hub: str) -> None:
        host, port = parse_hub(hub)
        reader, writer = await asyncio.wait_for(
            asyncio.open_connection(
                host, port, ssl=control_context(self.state_dir),
                server_hostname=host, limit=protocol.MAX_CONTROL_LINE_BYTES + 1,
            ),
            timeout=self.connect_timeout,
        )
        try:
            async with self.write_lock:
                writer.write(protocol.HANDSHAKE_CONTROL_LINE.encode("ascii"))
                await writer.drain()
                writer.write(protocol.encode_ndjson_frame(self._hello()))
                await writer.drain()
                while self._unsent_event is not None or not self.pending_events.empty():
                    frame = self._unsent_event if self._unsent_event is not None else self.pending_events.get_nowait()
                    self._unsent_event = frame
                    writer.write(protocol.encode_ndjson_frame(frame))
                    await writer.drain()
                    self._unsent_event = None
                self.writer = writer
            while not self.stopping and (line := await self._read_line(reader)):
                frame = protocol.decode_ndjson_frame(line)
                if "method" in frame:
                    self._track(self._answer(frame))
                elif frame.get("event") == protocol.EVENT_PING:
                    await self._send({"event": protocol.EVENT_PONG, "data": frame.get("data", {})})
                elif frame.get("event") == protocol.EVENT_OPEN_TUNNEL:
                    self._open_tunnel(hub, frame.get("data") or {})
        finally:
            self.writer = None
            for task in tuple(self.tasks):
                task.cancel()
            await asyncio.gather(*self.tasks, return_exceptions=True)
            writer.close()
            with suppress(OSError, TimeoutError):
                await asyncio.wait_for(writer.wait_closed(), 2)

    async def _read_line(self, reader: asyncio.StreamReader) -> bytes:
        read, wake = asyncio.ensure_future(reader.readline()), asyncio.ensure_future(self.wake.wait())
        await asyncio.wait({read, wake}, timeout=self.read_timeout, return_when=asyncio.FIRST_COMPLETED)
        wake.cancel()
        if read.done():
            return read.result()
        read.cancel()
        await asyncio.gather(read, return_exceptions=True)
        return b""

    async def _answer(self, frame: dict) -> None:
        try:
            await self._reply(frame)
        finally:
            if (upgrade := OWNED_UPGRADE.get()) is not None:
                upgrade.add_done_callback(self._restart_if_upgraded) if not upgrade.done() else self._restart_if_upgraded(upgrade)

    async def _reply(self, frame: dict) -> None:
        request_id = frame.get("id")
        try:
            if request_id is None or isinstance(request_id, (dict, list)):
                raise RPCError("invalid_request", "RPC id is required")
            params = frame.get("params", {})
            if not isinstance(params, dict):
                raise RPCError("invalid_params", "RPC params must be an object")
            response = {"id": request_id, "ok": True, "result": await self.rpc.call(frame["method"], params)}
        except RPCError as exc:
            response = {"id": request_id, "ok": False, "error": exc.as_dict()}
        except Exception as exc:
            response = _err_response(request_id, "internal_error", type(exc).__name__)
        try:
            coro = self._send(response)
            await (asyncio.wait_for(coro, UPGRADE_REPLY_TIMEOUT) if frame.get("method") == protocol.METHOD_NODE_CLI_UPGRADE else coro)
        except ValueError as exc:
            with suppress(ConnectionError, OSError):
                await self._send(_err_response(request_id, "response_too_large", str(exc)))
        except (TimeoutError, ConnectionError, OSError):
            return

    def _restart_if_upgraded(self, upgrade: asyncio.Future) -> None:
        if upgrade.cancelled() or upgrade.exception() is not None:
            return
        self.stopping = True
        self.wake.set()
        if self.writer is not None:
            self.writer.close()

    def _open_tunnel(self, hub: str, data: dict) -> None:
        try:
            stream_id, target_port, service_id = data["stream_id"], data["target_port"], data.get("service_id")
            if not self.supervisor.allows_port(target_port, service_id):
                raise PermissionError("unmanaged tunnel port")
        except (KeyError, TypeError, PermissionError):
            return
        self._track(
            open_tunnel(
                state_dir=self.state_dir, hub=hub, stream_id=stream_id,
                target_port=target_port, service_id=service_id, supervisor=self.supervisor,
            ),
            tunnel=True,
        )

    def _stop_if_migration_committed(self) -> bool:
        if not is_migration_committed(self.state_dir):
            return False
        self.migration_committed = True
        self.stopping = True
        print("node agent: runtime migration committed; exiting cleanly", file=sys.stderr)
        return True

    async def _connect_hub(
        self, hub: str, last_warning: tuple[str, str] | None
    ) -> tuple[bool, tuple[str, str] | None]:
        try:
            await self.run_once(hub)
            return True, None
        except (ConnectionError, OSError, TimeoutError, ValueError) as exc:
            if self._stop_if_migration_committed() or self.stopping:
                return False, last_warning
            reason = format_connect_failure(exc)
            if (hub, reason) != last_warning:
                last_warning = (hub, reason)
                print(f"node agent: connection to {hub} failed ({reason}); retrying", file=sys.stderr)
            return False, last_warning

    async def _run_hub_pass(
        self, last_warning: tuple[str, str] | None
    ) -> tuple[bool, tuple[str, str] | None]:
        connected_any = False
        for hub in self.hubs:
            if (upgrade := self.rpc.upgrade_task) is not None and not upgrade.done():
                await asyncio.wait([upgrade])
            if self.stopping or self._stop_if_migration_committed():
                break
            connected, last_warning = await self._connect_hub(hub, last_warning)
            if connected:
                connected_any = True
            if self.stopping or self._stop_if_migration_committed():
                break
        return connected_any, last_warning

    async def run(self) -> None:
        attempt, last_warning = 0, None
        while not self.stopping and not self._stop_if_migration_committed():
            connected_any, last_warning = await self._run_hub_pass(last_warning)
            if self.stopping:
                break
            attempt = 0 if connected_any else attempt + 1
            with suppress(TimeoutError):
                await asyncio.wait_for(self.wake.wait(), min(60.0, 0.25 * (2 ** min(attempt, 8))))

    async def _drain_tunnels(self) -> None:
        tunnels = tuple(self.tunnels)
        if not tunnels:
            return
        if self.migration_committed:
            if self.tunnel_drain_timeout is None:
                await asyncio.gather(*tunnels, return_exceptions=True)
                return
            await asyncio.wait(tunnels, timeout=self.tunnel_drain_timeout)
        remaining = tuple(task for task in tuple(self.tunnels) if not task.done())
        for task in remaining:
            task.cancel()
        if remaining:
            await asyncio.gather(*remaining, return_exceptions=True)

    def _autostart_manager(self) -> AutostartManager:
        if self.autostart is not None:
            return self.autostart
        if self.rpc.migrator is not None:
            return self.rpc.migrator.autostart
        return AutostartManager(self.state_dir)

    def _should_finalize_autostart(self, doc: JSONRecord | None) -> bool:
        if doc is None or doc.get("state") != "committed":
            return False
        if doc.get("autostart_activate") is not True or doc.get("autostart_handed_off") is True:
            return False
        switched = doc.get("autostart_switched")
        return isinstance(switched, dict) and switched.get("mode") not in (None, "", "none")

    def _finalize_migration_autostart(self) -> None:
        if not self.migration_committed or self._handoff_finalized:
            return
        self._handoff_finalized = True
        migration_path = self.state_dir / MIGRATION_FILENAME
        if not self._should_finalize_autostart(read_json_dict(migration_path, allow_symlink=False)):
            return
        try:
            self._autostart_manager().finalize_handoff(activate=True)
        except (OSError, subprocess.SubprocessError, ValueError, RuntimeError) as exc:
            detail = sanitize_text(str(exc), limit=256, single_line=True) or type(exc).__name__
            print(f"node agent: autostart handoff failed ({detail})", file=sys.stderr)
            return
        with suppress(OSError):
            latest = read_json_dict(migration_path, allow_symlink=False)
            if latest is not None and latest.get("state") == "committed":
                latest["autostart_handed_off"] = True
                atomic_write_json(migration_path, latest, mode=0o600)

    async def close(self, *, stop_services: bool = False) -> None:
        self.stopping = True
        await self.downloads.close()
        if self.writer is not None:
            self.writer.close()
            self.writer = None
        for task in tuple(self.tasks):
            task.cancel()
        await asyncio.gather(*self.tasks, return_exceptions=True)
        await self._drain_tunnels()
        await self.jobs.close()
        if stop_services:
            for record in self.supervisor.list():
                if record.get("status") in ("starting", "running"):
                    await self.supervisor.stop(record["service_id"])
        await self.supervisor.close()
        if self.migration_committed:
            await asyncio.to_thread(self._finalize_migration_autostart)


async def run_agent(
    state_dir: Path,
    hubs: list[str] | tuple[str, ...] | str | None = None,
    *,
    autostart: AutostartManager | None = None,
) -> bool:
    agent = NodeAgent(state_dir, hubs=hubs, autostart=autostart)
    try:
        await agent.run()
    finally:
        await agent.close()
    return agent.rpc.restart_requested
