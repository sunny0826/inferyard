"""Sanitized subprocess, service startup, and reconnect diagnostics for node operations."""

from __future__ import annotations

import asyncio
import re
import unicodedata
from pathlib import Path

from inferyard.contracts.redaction import redact_sensitive_text
from inferyard.node.service_probe import log_lines

_ANSI_ESCAPE = re.compile(r"\x1b\[[0-9;?]*[ -/]*[@-~]")
_UV_CHATTER_PREFIXES = (
    "resolving",
    "resolved ",
    "using cpython ",
    "using python ",
    "creating virtual environment",
    "prepared ",
    "downloaded ",
    "installed ",
    "audited ",
)
_ERROR_ANCHORS = ("error:", "× ", "x ", "traceback (most recent call last):")


def sanitize_text(raw: str | bytes | None, *, limit: int = 512, single_line: bool = False) -> str:
    if raw is None:
        return ""
    text = raw.decode("utf-8", errors="replace") if isinstance(raw, bytes) else str(raw)
    text = _ANSI_ESCAPE.sub("", text.replace("\r\n", "\n").replace("\r", "\n"))
    cleaned = "".join(
        ch for ch in text if ch in ("\n", "\t") or unicodedata.category(ch) != "Cc"
    )
    cleaned = redact_sensitive_text(cleaned)
    if single_line:
        cleaned = " ".join(cleaned.split())
        return cleaned[:limit] if len(cleaned) > limit else cleaned
    cleaned = cleaned.strip()
    return cleaned[-limit:] if len(cleaned) > limit else cleaned


def sanitized_log_lines(path: Path, *, max_lines: int = 8) -> list[str]:
    if max_lines <= 0:
        return []
    cleaned = [
        line
        for raw in log_lines(path)
        if (line := sanitize_text(raw, limit=512, single_line=True))
    ]
    return cleaned[-max_lines:]


def extract_subprocess_error(
    stderr: str | bytes | None,
    returncode: int,
    *,
    max_lines: int = 5,
    max_chars: int = 512,
) -> str:
    cleaned = sanitize_text(stderr, limit=8192)
    if not cleaned:
        return f"exit {returncode}"
    raw_lines = [line.rstrip() for line in cleaned.splitlines() if line.strip()]
    if not raw_lines:
        return f"exit {returncode}"

    kept: list[str] = []
    in_help = False
    for line in raw_lines:
        stripped = line.lstrip()
        lower = stripped.lower()
        indented = len(line) > len(stripped) and len(line) - len(stripped) >= 4
        if lower.startswith("help:"):
            in_help = True
            continue
        if in_help:
            if indented and not lower.startswith(_ERROR_ANCHORS):
                continue
            in_help = False
        kept.append(stripped)

    candidates = kept or [line.lstrip() for line in raw_lines]
    anchor_idx: int | None = None
    for idx, line in enumerate(candidates):
        if line.lower().startswith(_ERROR_ANCHORS):
            anchor_idx = idx
    if anchor_idx is not None:
        selected = candidates[anchor_idx : anchor_idx + max_lines]
    else:
        non_chatter = [
            line for line in candidates if not line.lower().startswith(_UV_CHATTER_PREFIXES)
        ]
        pool = non_chatter or candidates
        selected = pool[-max_lines:]

    summary = "\n".join(selected).strip()
    if not summary:
        return f"exit {returncode}"
    return summary[:max_chars] if len(summary) > max_chars else summary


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


async def wait_temp_service_ready(supervisor, service_id: str, cancel_marker: Path) -> None:
    ready_ev = supervisor.ready_event(service_id) if hasattr(supervisor, "ready_event") else None
    while True:
        if cancel_marker.exists():
            raise asyncio.CancelledError
        svc_rec = supervisor.services.get(service_id) or {}
        status = svc_rec.get("status")
        if status == "running":
            return
        if status != "starting":
            raise ServiceStartupError(svc_rec)
        if ready_ev is not None:
            try:
                await asyncio.wait_for(ready_ev.wait(), timeout=0.05)
            except TimeoutError:
                pass
        else:
            await asyncio.sleep(0.1)


def format_connect_failure(exc: BaseException, *, limit: int = 200) -> str:
    detail = sanitize_text(str(exc), limit=limit, single_line=True)
    name = type(exc).__name__
    if not detail or detail == name:
        return name
    combined = f"{name}: {detail}"
    return combined[:limit] if len(combined) > limit else combined
