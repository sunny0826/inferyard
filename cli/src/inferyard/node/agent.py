"""Resident mTLS node control loop with reconnect, RPC and on-demand tunnels."""

from __future__ import annotations

import asyncio
import sys
from contextlib import suppress
from pathlib import Path

from inferyard.contracts import node_protocol as protocol
from inferyard.node.credentials import load_config
from inferyard.node.diagnostics import format_connect_failure
from inferyard.node.download_manager import NodeDownloadManager
from inferyard.node.job_runner import JobRunner
from inferyard.node.join import node_hello, normalize_hubs, parse_hub
from inferyard.node.rpc import OWNED_UPGRADE, NodeRPC, RPCError
from inferyard.node.service_supervisor import ServiceSupervisor
from inferyard.node.tls import control_context
from inferyard.node.tunnel import open_tunnel
from inferyard.node.workspace_root import load_workspaces


UPGRADE_REPLY_TIMEOUT = 10.0
CONNECT_TIMEOUT = 15.0
READ_TIMEOUT = 90.0


class NodeAgent:
    def __init__(self, state_dir: Path, *, hubs=None):
        self.state_dir = state_dir
        self.config = load_config(state_dir)
        self.hubs = normalize_hubs(hubs or self.config["hub_addrs"])
        self.writer: asyncio.StreamWriter | None = None
        self.write_lock = asyncio.Lock()
        self.pending_events: asyncio.Queue[dict] = asyncio.Queue(maxsize=1024)
        self._unsent_event: dict | None = None
        self.connect_timeout = CONNECT_TIMEOUT
        self.read_timeout = READ_TIMEOUT
        self.supervisor = ServiceSupervisor(
            state_dir,
            allowed_ports=self.config.get("allowed_tunnel_ports", ()),
            event_sink=self.queue_event,
        )
        self.jobs = JobRunner(state_dir, self.supervisor, event_sink=self.queue_event)
        self.downloads = NodeDownloadManager(
            state_dir,
            load_workspaces(state_dir)[0],
            self.queue_event,
            supervisor=self.supervisor,
            jobs=self.jobs,
        )
        self.rpc = NodeRPC(state_dir, self.supervisor, self.jobs, downloads=self.downloads)
        self.tasks: set[asyncio.Task] = set()
        self.tunnels: set[asyncio.Task] = set()
        self.stopping = False
        self.wake = asyncio.Event()

    def _track(self, coroutine, *, tunnel: bool = False) -> asyncio.Task:
        task = asyncio.create_task(coroutine)
        target = self.tunnels if tunnel else self.tasks
        target.add(task)
        task.add_done_callback(target.discard)
        return task

    async def queue_event(self, event: str, data: dict) -> None:
        frame = {"event": event, "data": data}
        if self.writer is not None:
            try:
                await self._send(frame)
                return
            except (ConnectionError, OSError):
                pass
        if self.pending_events.full():
            self.pending_events.get_nowait()
        self.pending_events.put_nowait(frame)

    async def _send(self, frame: dict) -> None:
        async with self.write_lock:
            writer = self.writer
            if writer is None:
                raise ConnectionError("control connection is not active")
            writer.write(protocol.encode_ndjson_frame(frame))
            await writer.drain()

    def _hello(self) -> dict:
        return {
            "event": protocol.EVENT_HELLO,
            "data": node_hello(self.config, self.state_dir),
        }

    async def run_once(self, hub: str) -> None:
        host, port = parse_hub(hub)
        reader, writer = await asyncio.wait_for(
            asyncio.open_connection(
                host,
                port,
                ssl=control_context(self.state_dir),
                server_hostname=host,
                limit=protocol.MAX_CONTROL_LINE_BYTES + 1,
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
                    frame = (
                        self._unsent_event
                        if self._unsent_event is not None
                        else self.pending_events.get_nowait()
                    )
                    self._unsent_event = frame
                    writer.write(protocol.encode_ndjson_frame(frame))
                    await writer.drain()
                    self._unsent_event = None
                self.writer = writer
            while not self.stopping:
                line = await self._read_line(reader)
                if not line:
                    break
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
        read = asyncio.ensure_future(reader.readline())
        wake = asyncio.ensure_future(self.wake.wait())
        await asyncio.wait(
            {read, wake}, timeout=self.read_timeout, return_when=asyncio.FIRST_COMPLETED
        )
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
            upgrade = OWNED_UPGRADE.get()
            if upgrade is not None:
                if not upgrade.done():
                    upgrade.add_done_callback(self._restart_if_upgraded)
                else:
                    self._restart_if_upgraded(upgrade)

    async def _reply(self, frame: dict) -> None:
        request_id = frame.get("id")
        try:
            if request_id is None or isinstance(request_id, (dict, list)):
                raise RPCError("invalid_request", "RPC id is required")
            params = frame.get("params", {})
            if not isinstance(params, dict):
                raise RPCError("invalid_params", "RPC params must be an object")
            result = await self.rpc.call(frame["method"], params)
            response = {"id": request_id, "ok": True, "result": result}
        except RPCError as exc:
            response = {"id": request_id, "ok": False, "error": exc.as_dict()}
        except Exception as exc:
            response = {
                "id": request_id,
                "ok": False,
                "error": {"code": "internal_error", "message": type(exc).__name__},
            }
        try:
            if frame.get("method") == protocol.METHOD_NODE_CLI_UPGRADE:
                await asyncio.wait_for(self._send(response), UPGRADE_REPLY_TIMEOUT)
            else:
                await self._send(response)
        except TimeoutError:
            return
        except ValueError as exc:
            fallback = {
                "id": request_id,
                "ok": False,
                "error": {"code": "response_too_large", "message": str(exc)},
            }
            try:
                await self._send(fallback)
            except (ConnectionError, OSError):
                return
        except (ConnectionError, OSError):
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
            stream_id = data["stream_id"]
            target_port = data["target_port"]
            service_id = data.get("service_id")
            if not self.supervisor.allows_port(target_port, service_id):
                raise PermissionError("unmanaged tunnel port")
        except (KeyError, TypeError, PermissionError):
            return
        self._track(
            open_tunnel(
                state_dir=self.state_dir,
                hub=hub,
                stream_id=stream_id,
                target_port=target_port,
                service_id=service_id,
                supervisor=self.supervisor,
            ),
            tunnel=True,
        )

    async def run(self) -> None:
        attempt = 0
        last_warning: tuple[str, str] | None = None
        while not self.stopping:
            connected_any = False
            for hub in self.hubs:
                upgrade = self.rpc.upgrade_task
                if upgrade is not None and not upgrade.done():
                    await asyncio.wait([upgrade])
                if self.stopping:
                    break
                try:
                    await self.run_once(hub)
                    connected_any = True
                    attempt = 0
                    last_warning = None
                except (ConnectionError, OSError, TimeoutError, ValueError) as exc:
                    if not self.stopping:
                        reason = format_connect_failure(exc)
                        if (hub, reason) != last_warning:
                            last_warning = (hub, reason)
                            print(
                                f"node agent: connection to {hub} failed ({reason}); retrying",
                                file=sys.stderr,
                            )
                if self.stopping:
                    break
            if self.stopping:
                break
            if not connected_any:
                attempt += 1
            delay = min(60.0, 0.25 * (2 ** min(attempt, 8)))
            with suppress(TimeoutError):
                await asyncio.wait_for(self.wake.wait(), delay)

    async def close(self, *, stop_services: bool = False) -> None:
        self.stopping = True
        await self.downloads.close()
        if self.writer is not None:
            self.writer.close()
            self.writer = None
        for task in (*tuple(self.tasks), *tuple(self.tunnels)):
            task.cancel()
        await asyncio.gather(*self.tasks, *self.tunnels, return_exceptions=True)
        await self.jobs.close()
        if stop_services:
            for record in self.supervisor.list():
                if record.get("status") == "running":
                    await self.supervisor.stop(record["service_id"])
        await self.supervisor.close()


async def run_agent(state_dir: Path, hubs=None) -> bool:
    agent = NodeAgent(state_dir, hubs=hubs)
    try:
        await agent.run()
    finally:
        await agent.close()
    return agent.rpc.restart_requested
