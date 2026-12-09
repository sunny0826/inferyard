"""Sanitized subprocess, service startup, and reconnect diagnostics for node operations."""

from __future__ import annotations

import asyncio
from collections.abc import Mapping
from pathlib import Path
from typing import TYPE_CHECKING, Protocol

from inferyard.contracts.redaction import extract_subprocess_error, sanitize_text
from inferyard.node.service_probe import log_lines

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


class _WaitableSupervisor(Protocol):
    services: Mapping[str, JSONRecord]

__all__ = [
    "ServiceStartupError",
    "extract_subprocess_error",
    "sanitize_text",
    "sanitized_log_lines",
    "wait_temp_service_ready",
]


def sanitized_log_lines(path: Path, *, max_lines: int = 8) -> list[str]:
    if max_lines <= 0:
        return []
    cleaned = [
        line
        for raw in log_lines(path)
        if (line := sanitize_text(raw, limit=512, single_line=True))
    ]
    return cleaned[-max_lines:]


class ServiceStartupError(RuntimeError):
    """Raised when a temporary managed service exits before becoming ready."""

    def __init__(self, svc_rec: dict):
        code = str(svc_rec.get("error") or "engine_start_failed")
        super().__init__(code)
        self.code = code
        raw_exit = svc_rec.get("exit_code")
        self.exit_code: int | None = raw_exit if type(raw_exit) is int else None
        raw_tail = svc_rec.get("log_tail")
        lines = (
            [str(item) for item in raw_tail if str(item).strip()]
            if isinstance(raw_tail, list)
            else str(raw_tail).splitlines()
            if isinstance(raw_tail, str)
            else []
        )
        self.log_tail = sanitize_text("\n".join(lines[-20:]), limit=2048)

    def as_error_dict(self) -> dict:
        details: dict[str, object] = {}
        if self.exit_code is not None:
            details["exit_code"] = self.exit_code
        if self.log_tail:
            details["log_tail"] = self.log_tail
        return {
            "code": self.code,
            "message": self.code,
            "limitations": [self.code],
            **({"details": details} if details else {}),
        }


async def wait_temp_service_ready(
    supervisor: _WaitableSupervisor, service_id: str, cancel_marker: Path
) -> None:
    ready_fn = getattr(supervisor, "ready_event", None)
    ready_ev = ready_fn(service_id) if callable(ready_fn) else None
    while True:
        if cancel_marker.exists():
            raise asyncio.CancelledError
        svc_rec = supervisor.services.get(service_id) or {}
        status = svc_rec.get("status")
        if status == "running":
            return
        if status != "starting":
            raise ServiceStartupError(dict(svc_rec))
        if isinstance(ready_ev, asyncio.Event):
            try:
                await asyncio.wait_for(ready_ev.wait(), timeout=0.05)
            except TimeoutError:
                pass
        else:
            await asyncio.sleep(0.1)
