"""Run node-local model acquisition and engine installation outside the control loop."""

from __future__ import annotations

import asyncio
import io
import json
import os
import shutil
import signal
import subprocess
import sys
from collections.abc import Awaitable, Callable
from contextlib import redirect_stderr, suppress
from dataclasses import dataclass, field
from pathlib import Path
from typing import TYPE_CHECKING
from urllib.parse import parse_qs, quote, urlsplit
from uuid import uuid4

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRows

from inferyard._io import taskkill_tree
from inferyard.contracts import node_protocol as protocol
from inferyard.node._common import now_iso as _timestamp
from inferyard.node.engine_ops import cleanup_replaced_engine, plan_engine_download
from inferyard.node.rpc import NodeRPC, RPCError, _engine_destination, _uses_managed_venv
from inferyard.provisioning.http_client import validate_proxy_origin
from inferyard.provisioning.model_resolve import ResolvableModelSource, parse_resolvable_source, resolve_model_url
from inferyard.provisioning.model_source import REVISION
from inferyard.provisioning.model_source_download import acquire
from inferyard.provisioning.preparation_io import PreparationError, linked

_WORKER = "from inferyard.node.download_manager import _worker; _worker()"
_WORKER_FRAME_PREFIX = "\x1eINFERYARD_DOWNLOAD:"
_WORKER_FRAME_PREFIX_BYTES = _WORKER_FRAME_PREFIX.encode("ascii")
_WORKER_STREAM_LIMIT = 1024 * 1024
_SOURCE_NAMES = ("huggingface", "modelscope", "github", "")


def _text(params: dict, key: str) -> str:
    value = params.get(key, "")
    if not isinstance(value, str) or "\x00" in value:
        raise ValueError(f"{key} must be a string")
    return value


def _safe_name(name: str) -> str:
    if (
        not name or name in (".", "..") or name != name.strip()
        or any(ord(char) < 32 or char in '/\\:<>|?*"' for char in name)
        or (os.name == "nt" and os.path.isreserved(name))
    ):
        raise ValueError("invalid download output name")
    return name


def _model_source(url: str) -> ResolvableModelSource:
    parsed = urlsplit(url)
    if parsed.netloc.lower() == "modelscope.cn":
        path = parsed.path.rstrip("/")
        if path.startswith("/api/v1/models/") and path.endswith("/repo"):
            repo = path.removeprefix("/api/v1/models/").removesuffix("/repo")
            query = parse_qs(parsed.query)
            ref, filename = query.get("Revision", []), query.get("FilePath", [])
            if parsed.scheme != "https" or parsed.fragment or set(query) != {"Revision", "FilePath"} or len(ref) != 1 or len(filename) != 1:
                raise PreparationError("invalid_model_source")
            url = f"https://modelscope.cn/{repo}/blob/{quote(ref[0], safe='')}/{quote(filename[0], safe='/')}"
        if path.startswith("/models/") and len(path.split("/")) in (4, 5):
            return parse_resolvable_source(url.rstrip("/"), kind="directory")
    return parse_resolvable_source(url.rstrip("/"))


def _download_model(url: str, destination: Path, params: dict) -> dict:
    source = _model_source(url)
    proxy = params.get("proxy_origin")
    mode = "tree" if source.kind == "directory" else "blob"
    suffix = f"/{quote(source.path, safe='/')}" if source.path else ""
    prefix = f"https://{source.host}/{source.repository}/{mode}"
    if REVISION.fullmatch(source.ref):
        pinned = f"{prefix}/{source.ref.lower()}{suffix}"
    else:
        pinned = resolve_model_url(f"{prefix}/{quote(source.ref, safe='')}{suffix}", kind=source.kind, proxy_origin=proxy)["pinned_url"]
    return acquire(
        pinned, destination, kind=source.kind, progress_stream=True,
        resume=params.get("resume") is True, proxy_origin=proxy,
    )


class _FramedProgressWriter(io.TextIOBase):
    """Forward only valid transfer.progress JSON lines framed with _WORKER_FRAME_PREFIX."""

    def __init__(self, target) -> None:
        self._target = target
        self._pending = ""

    def writable(self) -> bool:
        return True

    def write(self, text: str) -> int:
        if not text:
            return 0
        self._pending += text
        while "\n" in self._pending:
            line, self._pending = self._pending.split("\n", 1)
            self._emit(line.removesuffix("\r"))
        return len(text)

    def flush(self) -> None:
        if self._pending:
            line, self._pending = self._pending, ""
            self._emit(line.removesuffix("\r"))
        self._target.flush()

    def _emit(self, line: str) -> None:
        if not line.startswith("{"):
            return
        try:
            payload = json.loads(line)
        except ValueError:
            return
        if isinstance(payload, dict) and payload.get("event") == "transfer.progress":
            self._target.write(f"{_WORKER_FRAME_PREFIX}{json.dumps(payload, separators=(',', ':'))}\n")
            self._target.flush()


def _worker() -> None:
    request = json.load(sys.stdin.buffer)
    params, destination = request["params"], Path(request["destination"])
    try:
        progress_writer = _FramedProgressWriter(sys.stdout)
        with redirect_stderr(progress_writer):
            if params["kind"] == "model":
                details = _download_model(params["source_url"], destination, params)
                expected_sha = str(params.get("expected_sha256") or "").strip().lower()
                if expected_sha and str(details.get("sha256") or "").strip().lower() != expected_sha:
                    raise PreparationError("checksum_mismatch")
            else:
                details = NodeRPC._install_engine(destination, params, progress_stream=True).get("details") or {}
        progress_writer.flush()
        response = {"result": {"bytes": details.get("bytes")}}
    except PreparationError as exc:
        response = {"error": {"code": exc.reason, "message": exc.reason}}
    except RPCError as exc:
        response = {"error": {"code": exc.code, "message": exc.message}}
    except (OSError, RuntimeError, TypeError, ValueError, subprocess.SubprocessError) as exc:
        response = {"error": {"code": "download_failed", "message": f"{type(exc).__name__}: {exc}"}}
    print(f"{_WORKER_FRAME_PREFIX}{json.dumps(response)}", flush=True)


async def _stop_worker(process: asyncio.subprocess.Process) -> None:
    if process.returncode is not None:
        return
    if os.name == "nt":
        await asyncio.to_thread(taskkill_tree, process.pid)
        with suppress(ProcessLookupError):
            process.kill()
    else:
        with suppress(ProcessLookupError):
            os.killpg(process.pid, signal.SIGINT)
        try:
            await asyncio.wait_for(process.wait(), timeout=0.5)
        except TimeoutError:
            with suppress(ProcessLookupError):
                os.killpg(process.pid, signal.SIGKILL)


def _engine_part_names(params: dict) -> set[str]:
    from inferyard.provisioning.linux_cuda_runtime import engine_part_names_from_params

    return engine_part_names_from_params(params)


def _resumable_engine_dir(path: Path, params: dict) -> bool:
    allowed = _engine_part_names(params)
    return all(entry.is_file() and entry.name in allowed for entry in path.iterdir())


@dataclass(slots=True)
class _Download:
    record: dict
    destination: Path
    keep_partial: bool
    preserve_destination: bool = False
    cleanup_only: bool = False
    replace_unit: Path | None = None
    stop: asyncio.Event = field(default_factory=asyncio.Event)
    runner: asyncio.Task | None = None


class NodeDownloadManager:
    def __init__(
        self, state_dir: Path, workspace: Path,
        event_sink: Callable[[str, dict], Awaitable[None]] | None = None,
        *, supervisor=None, jobs=None,
    ) -> None:
        self.state_dir, self.workspace = state_dir.absolute(), workspace.absolute()
        self.previous_workspaces: list[Path] = []
        self.event_sink, self.supervisor, self.jobs = event_sink, supervisor, jobs
        self.downloads: dict[str, _Download] = {}
        self.closed = False

    def _destination(self, kind: str, params: dict, source_url: str) -> Path:
        if kind == "engine":
            destination = _engine_destination(self.workspace, params)
            _safe_name(destination.name)
        else:
            try:
                model = _model_source(source_url)
            except PreparationError as exc:
                raise ValueError(exc.reason) from exc
            default = (model.path or model.repository).rsplit("/", 1)[-1]
            destination = self.workspace / "models" / _safe_name(_text(params, "out_name") or default.removesuffix(".gguf"))
        for directory in (self.workspace, destination.parent, destination):
            if os.path.lexists(directory) and linked(directory):
                raise ValueError("download output cannot be a symlink")
        return destination

    def start(self, params: dict) -> dict:
        if self.closed:
            raise RPCError("operation_failed", "download manager is closed")
        task_id = _text(params, "task_id") or uuid4().hex
        kind, title, source_url, source = (_text(params, k) for k in ("kind", "title", "source_url", "source"))
        if kind not in ("model", "engine") or not title.strip() or source not in _SOURCE_NAMES:
            raise ValueError("invalid download kind, title, or source")
        managed = kind == "engine" and _uses_managed_venv(params)
        if managed:
            for key in ("packages", "wheel_urls"):
                values = params.get(key)
                if values is not None and (not isinstance(values, list) or any(not isinstance(v, str) or v.startswith("-") for v in values)):
                    raise ValueError(f"{key} must contain package names or URLs")
        if not source_url and not managed:
            raise ValueError("source_url is required")
        try:
            validate_proxy_origin(params.get("proxy_origin"))
        except PreparationError as exc:
            raise ValueError(exc.reason) from exc
        total = params.get("total_bytes", 0)
        if type(total) is not int or not 0 <= total < 2**63:
            raise ValueError("total_bytes must be a non-negative integer")
        if kind != "engine":
            if params.get("upgrade") not in (None, False) or params.get("replace_path") is not None:
                raise ValueError("upgrade and replace_path are only supported for engines")
            destination, preserve_dest, cleanup_only, replace_unit = self._destination(kind, params, source_url), False, False, None
        else:
            default_dest = (
                self.workspace / "engines"
                if params.get("upgrade") is True and managed and params.get("replace_path")
                else self._destination(kind, params, source_url)
            )
            plan = plan_engine_download(
                params, managed=managed, workspaces=[self.workspace, *self.previous_workspaces],
                default_dest=default_dest, supervisor=self.supervisor, jobs=self.jobs,
            )
            destination, preserve_dest, cleanup_only, replace_unit = (
                plan.destination, plan.in_place_upgrade or plan.cleanup_only, plan.cleanup_only, plan.replace_unit
            )

        keep_partial = params.get("resume") is True and not managed
        if task_id in self.downloads:
            raise RPCError("conflict", "download task_id already exists")
        if any(d.destination == destination and d.record["finished_at"] is None for d in self.downloads.values()):
            raise RPCError("conflict", "download output is already in use")
        if not preserve_dest and destination.exists() and (
            not keep_partial or not destination.is_dir() or (kind == "engine" and not _resumable_engine_dir(destination, params))
        ):
            raise RPCError("conflict", "download output already exists")
        record = {
            "task_id": task_id, "kind": kind, "title": title, "format": _text(params, "format"),
            "source": source, "source_url": source_url, "state": "queued", "stage": "queued",
            "downloaded_bytes": 0, "total_bytes": total, "bytes_per_second": 0.0,
            "percent": 0.0 if total else None, "out_path": "", "error": None,
            "started_at": _timestamp(), "finished_at": None,
        }
        download = _Download(
            record, destination, keep_partial,
            preserve_destination=preserve_dest, cleanup_only=cleanup_only, replace_unit=replace_unit,
        )
        self.downloads[task_id] = download
        download.runner = asyncio.create_task(self._run(download, params.copy()))
        return record.copy()

    def list(self) -> JSONRows:
        return [download.record.copy() for download in self.downloads.values()]

    async def cancel(self, task_id: str) -> dict:
        if not isinstance(task_id, str) or not task_id:
            raise ValueError("task_id must be a non-empty string")
        if (download := self.downloads.get(task_id)) is None:
            raise RPCError("not_found", "download task not found")
        if download.runner is not None and download.record["finished_at"] is None:
            download.stop.set()
            await asyncio.shield(download.runner)
        return download.record.copy()

    async def close(self) -> None:
        self.closed = True
        active = []
        for download in self.downloads.values():
            if download.runner is not None and not download.runner.done():
                download.stop.set()
                active.append(download.runner)
        await asyncio.gather(*active)

    async def _emit(self, download: _Download) -> None:
        if self.event_sink is not None:
            await self.event_sink(protocol.EVENT_DOWNLOAD_UPDATED, {"download": download.record.copy()})

    async def _run(self, download: _Download, params: dict) -> None:
        record, error, completed, started = download.record, None, None, False
        try:
            if not download.stop.is_set():
                if download.cleanup_only:
                    completed = {"result": {"bytes": 0}}
                else:
                    download.destination.parent.mkdir(parents=True, exist_ok=True)
                    started = True
                    completed = await self._run_worker(download, params)
                    if completed is not None:
                        error = completed.get("error")
        except Exception as exc:
            error = {"code": "download_failed", "message": f"{type(exc).__name__}: {exc}"}

        if completed is not None and "result" in completed:
            received = max(record["downloaded_bytes"], completed["result"].get("bytes") or 0)
            cleanup_err = (
                await asyncio.to_thread(
                    cleanup_replaced_engine, download.replace_unit, download.destination,
                    [self.workspace, *self.previous_workspaces], self.supervisor, self.jobs,
                )
                if download.replace_unit is not None else None
            )
            record.update(
                downloaded_bytes=received,
                total_bytes=received or record["total_bytes"],
                out_path=str(download.destination),
                **({"state": "failed", "error": cleanup_err} if cleanup_err is not None else {"state": "done", "percent": 100.0}),
            )
        else:
            checksum_failed = bool(error and error.get("code") == "checksum_mismatch")
            if (
                started and not download.preserve_destination
                and (not download.keep_partial or checksum_failed or (download.stop.is_set() and record["kind"] == "engine"))
                and (not error or error["message"] != "output_exists") and download.destination.is_dir()
            ):
                try:
                    await asyncio.to_thread(shutil.rmtree, download.destination)
                except OSError as exc:
                    error = {"code": "cleanup_failed", "message": type(exc).__name__} if error is None else {**error, "cleanup_warning": type(exc).__name__}
            if download.stop.is_set() and (not error or error["code"] != "cleanup_failed"):
                record["state"] = "cancelled"
            else:
                record.update(state="failed", error=error or {"code": "download_failed", "message": "worker exited"})
        record.update(stage=record["state"], bytes_per_second=0.0, finished_at=_timestamp())
        await self._emit(download)

    async def _run_worker(self, download: _Download, params: dict) -> dict | None:
        process = await asyncio.create_subprocess_exec(
            sys.executable, "-P", "-u", "-c", _WORKER,
            stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.DEVNULL,
            cwd=self.state_dir, start_new_session=os.name != "nt", limit=_WORKER_STREAM_LIMIT,
        )
        reader, cancel = asyncio.create_task(self._read_worker(process, download, params)), asyncio.create_task(download.stop.wait())
        try:
            done, _ = await asyncio.wait((reader, cancel), return_when=asyncio.FIRST_COMPLETED)
            if reader not in done:
                await _stop_worker(process)
            return await reader
        finally:
            cancel.cancel()
            if not reader.done():
                reader.cancel()
            await asyncio.gather(reader, cancel, return_exceptions=True)
            if process.returncode is None:
                await _stop_worker(process)
            await process.wait()

    async def _read_worker(self, process: asyncio.subprocess.Process, download: _Download, params: dict) -> dict | None:
        request = json.dumps({"params": params, "destination": str(download.destination)})
        with suppress(BrokenPipeError, ConnectionResetError):
            process.stdin.write(request.encode())
            await process.stdin.drain()
        process.stdin.close()
        download.record.update(state="downloading", stage="starting")
        if not download.stop.is_set():
            await self._emit(download)
        response = None
        while line := await process.stdout.readline():
            if not line.startswith(_WORKER_FRAME_PREFIX_BYTES):
                continue
            try:
                payload = json.loads(line[len(_WORKER_FRAME_PREFIX_BYTES) :])
            except ValueError:
                continue
            if not isinstance(payload, dict):
                continue
            if payload.get("event") == "transfer.progress":
                if not download.stop.is_set() and isinstance(payload.get("stage"), str) and isinstance(payload.get("downloaded_bytes"), int):
                    self._progress(download.record, payload)
                    await self._emit(download)
            elif "result" in payload or "error" in payload:
                response = payload
        return response if await process.wait() == 0 else None

    @staticmethod
    def _progress(record: dict, payload: dict) -> None:
        stage, received = payload["stage"], payload["downloaded_bytes"]
        total = payload.get("total_bytes") or record["total_bytes"]
        percent = payload.get("percent")
        if percent is None and total:
            percent = round(min(100.0, 100 * received / total), 2)
        record.update(
            state="downloading" if stage.startswith("downloading") else "preparing",
            stage=stage, downloaded_bytes=received, total_bytes=total,
            bytes_per_second=payload.get("bytes_per_second") or 0.0, percent=percent,
        )
