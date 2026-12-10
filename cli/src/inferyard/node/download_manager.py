"""Short-lived download worker for node-local model acquisition and engine installation."""

from __future__ import annotations

import io
import json
import subprocess
import sys
from contextlib import redirect_stderr
from dataclasses import asdict
from pathlib import Path
from typing import TYPE_CHECKING, TextIO
from urllib.parse import parse_qs, quote, urlsplit

from inferyard.node._common import RPCError
from inferyard.node.engine_venv import install_managed_venv
from inferyard.provisioning.model_resolve import (
    ResolvableModelSource,
    parse_resolvable_source,
    resolve_model_url,
)
from inferyard.provisioning.model_source import REVISION
from inferyard.provisioning.model_source_download import acquire
from inferyard.provisioning.preparation_io import PreparationError

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

_WORKER = "from inferyard.node.download_manager import _worker; _worker()"
_WORKER_FRAME_PREFIX = "\x1eINFERYARD_DOWNLOAD:"


def _opt_str(value: JSONValue) -> str | None:
    return value if isinstance(value, str) else None


def _opt_str_or_list(value: JSONValue) -> str | list[str] | None:
    if isinstance(value, str):
        return value
    if isinstance(value, list) and all(isinstance(item, str) for item in value):
        return [item for item in value if isinstance(item, str)]
    return None


def _opt_runtime_sources(value: JSONValue) -> list[JSONRecord | str] | None:
    if not isinstance(value, list):
        return None
    return [item for item in value if isinstance(item, (dict, str))]


def _uses_managed_venv(params: JSONRecord) -> bool:
    mode = str(params.get("install_mode") or "").strip()
    return mode == "managed_venv" or (
        not mode and bool(params.get("packages") or params.get("wheel_urls"))
    )


def _install_engine(
    destination: Path, params: JSONRecord, *, progress_stream: bool
) -> JSONRecord:
    from inferyard.application.preparation import execute_engine_prepare
    from inferyard.application.types import CommandRequest

    if _uses_managed_venv(params):
        return install_managed_venv(
            destination,
            params,
            progress_stream=progress_stream,
            upgrade=params.get("upgrade") is True,
        )
    source = params.get("source_url") or params.get("source")
    if not isinstance(source, str) or not source:
        raise ValueError("engine source URL is required")
    destination.parent.mkdir(parents=True, exist_ok=True)
    raw_timeout = params.get("timeout_seconds", 1800)
    timeout_s = float(raw_timeout) if isinstance(raw_timeout, (int, float)) else 1800.0
    code, result = execute_engine_prepare(
        CommandRequest(
            "engine prepare",
            engine_source_url=source,
            out=destination,
            expected_sha256=_opt_str(params.get("expected_sha256")),
            runtime_profile=_opt_str(params.get("runtime_profile")),
            runtime_source_url=_opt_str_or_list(params.get("runtime_source_url")),
            runtime_expected_sha256=_opt_str_or_list(params.get("runtime_expected_sha256")),
            runtime_sources=_opt_runtime_sources(params.get("runtime_sources")),
            engine_timeout_seconds=timeout_s,
            progress_stream=progress_stream,
            resume_transfer=params.get("resume") is True,
            proxy_origin=_opt_str(params.get("proxy_origin")),
        )
    )
    if code != 0:
        reason = ",".join(result.limitations) or "engine_install_failed"
        cause = result.details.get("failure_cause") if isinstance(result.details, dict) else None
        raise RPCError(str(cause) if cause else "engine_install_failed", reason)
    return asdict(result)


def _model_source(url: str) -> ResolvableModelSource:
    parsed = urlsplit(url)
    if parsed.netloc.lower() == "modelscope.cn":
        path = parsed.path.rstrip("/")
        if path.startswith("/api/v1/models/") and path.endswith("/repo"):
            repo = path.removeprefix("/api/v1/models/").removesuffix("/repo")
            query = parse_qs(parsed.query)
            ref, filename = query.get("Revision", []), query.get("FilePath", [])
            if (
                parsed.scheme != "https"
                or parsed.fragment
                or set(query) != {"Revision", "FilePath"}
                or len(ref) != 1
                or len(filename) != 1
            ):
                raise PreparationError("invalid_model_source")
            url = (
                f"https://modelscope.cn/{repo}/blob/"
                f"{quote(ref[0], safe='')}/{quote(filename[0], safe='/')}"
            )
        if path.startswith("/models/") and len(path.split("/")) in (4, 5):
            return parse_resolvable_source(url.rstrip("/"), kind="directory")
    return parse_resolvable_source(url.rstrip("/"))


def _download_model(url: str, destination: Path, params: JSONRecord) -> JSONRecord:
    source = _model_source(url)
    proxy = _opt_str(params.get("proxy_origin"))
    mode = "tree" if source.kind == "directory" else "blob"
    suffix = f"/{quote(source.path, safe='/')}" if source.path else ""
    prefix = f"https://{source.host}/{source.repository}/{mode}"
    if REVISION.fullmatch(source.ref):
        pinned = f"{prefix}/{source.ref.lower()}{suffix}"
    else:
        pinned = resolve_model_url(
            f"{prefix}/{quote(source.ref, safe='')}{suffix}",
            kind=source.kind,
            proxy_origin=proxy,
        )["pinned_url"]
    return acquire(
        pinned,
        destination,
        kind=source.kind,
        progress_stream=True,
        resume=params.get("resume") is True,
        proxy_origin=proxy,
    )


class _FramedProgressWriter(io.TextIOBase):
    """Forward only valid transfer.progress JSON lines framed with _WORKER_FRAME_PREFIX."""

    def __init__(self, target: TextIO) -> None:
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
            encoded = json.dumps(payload, separators=(",", ":"))
            self._target.write(f"{_WORKER_FRAME_PREFIX}{encoded}\n")
            self._target.flush()


def _preparation_error_payload(exc: PreparationError) -> JSONRecord:
    payload: JSONRecord = {"code": exc.reason, "message": exc.reason}
    if isinstance(exc.details, dict):
        safe_details: JSONRecord = {}
        for key in ("failure_stage", "failure_cause"):
            val = exc.details.get(key)
            if isinstance(val, str) and val:
                safe_details[key] = val
        if safe_details:
            payload["details"] = safe_details
    return payload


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
                installed = _install_engine(destination, params, progress_stream=True)
                raw_details = installed.get("details")
                details = raw_details if isinstance(raw_details, dict) else {}
        progress_writer.flush()
        response: JSONRecord = {"result": {"bytes": details.get("bytes")}}
    except PreparationError as exc:
        response = {"error": _preparation_error_payload(exc)}
    except RPCError as exc:
        response = {"error": {"code": exc.code, "message": exc.message}}
    except (OSError, RuntimeError, TypeError, ValueError, subprocess.SubprocessError) as exc:
        response = {"error": {"code": "download_failed", "message": f"{type(exc).__name__}: {exc}"}}
    print(f"{_WORKER_FRAME_PREFIX}{json.dumps(response)}", flush=True)
