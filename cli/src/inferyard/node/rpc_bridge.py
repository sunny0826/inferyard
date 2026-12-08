"""Lightweight NDJSON stdio bridge exposing Python NodeRPC to Go inferyardd."""

from __future__ import annotations

import argparse
import asyncio
import json
import subprocess
import sys
import threading
from pathlib import Path
from typing import TYPE_CHECKING, TextIO

from inferyard.node._common import read_json_dict
from inferyard.node.credentials import CONFIG_NAME, default_state_dir
from inferyard.node.download_manager import NodeDownloadManager
from inferyard.node.job_runner import JobRunner
from inferyard.node.rpc import NodeRPC, RPCError
from inferyard.node.service_supervisor import ServiceSupervisor
from inferyard.node.workspace_root import load_workspaces

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue


def _cancel_error(req_id: str) -> JSONRecord:
    return {"id": req_id, "error": {"code": "cancelled", "message": "request cancelled"}}


class RPCBridge:
    def __init__(
        self,
        state_dir: Path,
        *,
        stdin: TextIO | None = None,
        stdout: TextIO | None = None,
        rpc: NodeRPC | None = None,
    ) -> None:
        resolved = state_dir.expanduser().resolve()
        self.state_dir = resolved
        self._stdin = stdin if stdin is not None else sys.stdin
        self._stdout = stdout if stdout is not None else sys.stdout
        self._write_lock = threading.Lock()
        self._inflight: dict[str, asyncio.Task[None]] = {}
        self._cancelled: set[str] = set()
        self._closing = False
        if rpc is not None:
            self.rpc = rpc
            self.supervisor = rpc.supervisor
            self.jobs = rpc.jobs
            self.downloads = rpc.downloads
        else:
            config = read_json_dict(resolved / CONFIG_NAME, allow_symlink=False) or {}
            raw_ports = config.get("allowed_tunnel_ports")
            ports = [p for p in raw_ports if type(p) is int] if isinstance(raw_ports, list) else []
            self.supervisor = ServiceSupervisor(resolved, allowed_ports=ports, event_sink=self.emit)
            self.jobs = JobRunner(resolved, self.supervisor, event_sink=self.emit)
            self.downloads = NodeDownloadManager(
                resolved,
                load_workspaces(resolved)[0],
                self.emit,
                supervisor=self.supervisor,
                jobs=self.jobs,
            )
            self.rpc = NodeRPC(resolved, self.supervisor, self.jobs, downloads=self.downloads)

    def _send(self, frame: JSONRecord) -> None:
        if self._closing:
            return
        line = json.dumps(frame, separators=(",", ":"), ensure_ascii=False) + "\n"
        with self._write_lock:
            if self._closing:
                return
            try:
                self._stdout.write(line)
                self._stdout.flush()
            except OSError:
                self._closing = True

    async def emit(self, event: str, data: JSONRecord) -> None:
        self._send({"event": event, "data": data})

    async def _execute(self, req_id: str, method: str, params: JSONRecord) -> None:
        try:
            result = await self.rpc.call(method, params)
        except asyncio.CancelledError:
            if req_id in self._cancelled:
                self._send(_cancel_error(req_id))
            raise
        except RPCError as exc:
            self._send({"id": req_id, "error": exc.as_dict()})
        except (
            OSError,
            RuntimeError,
            LookupError,
            TypeError,
            ValueError,
            AttributeError,
            subprocess.SubprocessError,
        ) as exc:
            print(f"rpc_bridge: RPC {method} failed ({type(exc).__name__})", file=sys.stderr)
            self._send({"id": req_id, "error": {"code": "internal_error", "message": type(exc).__name__}})
        else:
            if req_id in self._cancelled:
                self._send(_cancel_error(req_id))
            else:
                self._send_result(req_id, result)
        finally:
            self._inflight.pop(req_id, None)
            self._cancelled.discard(req_id)

    def _send_result(self, req_id: str, result: JSONValue) -> None:
        try:
            self._send({"id": req_id, "result": result})
        except (TypeError, ValueError):
            self._send({
                "id": req_id,
                "error": {"code": "internal_error", "message": "failed to serialize RPC result"},
            })

    def _cancel_request(self, cancel_id: JSONValue) -> None:
        if not isinstance(cancel_id, str) or not cancel_id:
            return
        task = self._inflight.get(cancel_id)
        if task is not None and not task.done():
            self._cancelled.add(cancel_id)
            task.cancel()

    def _handle_line(self, raw_line: str) -> None:
        stripped = raw_line.strip()
        if not stripped:
            return
        try:
            frame = json.loads(stripped)
        except ValueError:
            print("rpc_bridge: ignoring malformed JSON line", file=sys.stderr)
            return
        if not isinstance(frame, dict):
            return
        if "cancel_id" in frame:
            self._cancel_request(frame.get("cancel_id"))
            return
        req_id = frame.get("id")
        if not isinstance(req_id, str) or not req_id:
            return
        method = frame.get("method")
        if not isinstance(method, str) or not method:
            self._send({"id": req_id, "error": {"code": "invalid_request", "message": "RPC method is required"}})
            return
        raw_params = frame.get("params")
        params: JSONRecord = {} if raw_params is None else raw_params
        if not isinstance(params, dict):
            self._send({"id": req_id, "error": {"code": "invalid_params", "message": "RPC params must be an object"}})
            return
        if req_id in self._inflight:
            self._send({"id": req_id, "error": {"code": "duplicate_request_id", "message": "request_id already active"}})
            return
        self._inflight[req_id] = asyncio.create_task(self._execute(req_id, method, params))

    async def close(self) -> None:
        self._closing = True
        pending = tuple(self._inflight.values())
        for task in pending:
            task.cancel()
        if pending:
            await asyncio.gather(*pending, return_exceptions=True)
        if self.downloads is not None:
            await self.downloads.close()
        if self.jobs is not None:
            await self.jobs.close()
        if self.supervisor is not None:
            await self.supervisor.close()

    async def run(self) -> None:
        try:
            while not self._closing:
                line = await asyncio.to_thread(self._stdin.readline)
                if not line:
                    break
                self._handle_line(line)
        finally:
            await self.close()


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="InferYard NodeRPC NDJSON stdio bridge")
    parser.add_argument("--state-dir", type=Path, default=None)
    args = parser.parse_args(argv)
    state_dir = args.state_dir if args.state_dir is not None else default_state_dir()
    proto_out = sys.stdout
    sys.stdout = sys.stderr
    try:
        asyncio.run(RPCBridge(state_dir, stdin=sys.stdin, stdout=proto_out).run())
    finally:
        sys.stdout = proto_out
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
