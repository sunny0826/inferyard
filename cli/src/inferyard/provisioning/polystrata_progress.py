"""Progress stream line parser for PolyStrata setup.py output."""

from __future__ import annotations

from dataclasses import dataclass
import json
import math
import re
from typing import TYPE_CHECKING

from inferyard.provisioning.transfer_progress import ProgressEmitter

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

_STEP_RE = re.compile(r"^===\s*Step\s+(\d+)\s*:\s*(.+?)\s*===$", re.IGNORECASE)
_DOWNLOAD_LINE_RE = re.compile(
    r"^\s*(.+?):\s*([0-9]+(?:\.[0-9]+)?)\s*/\s*([0-9]+(?:\.[0-9]+)?)\s*"
    r"(GB|GiB|MB|MiB|KB|KiB)\s*\(([0-9]+(?:\.[0-9]+)?)%\)",
    re.IGNORECASE,
)
_DOWNLOAD_UNKNOWN_TOTAL_RE = re.compile(
    r"^\s*(.+?):\s*([0-9]+(?:\.[0-9]+)?)\s*(GB|GiB|MB|MiB|KB|KiB)\s*$", re.IGNORECASE
)
_NON_DOWNLOAD_SIZE_LABELS = ("memory", "ram", "vram", "disk", "free", "available", "total", "size")
_CMAKE_PCT_RE = re.compile(r"^\[\s*(\d{1,3})%\]\s*(.*)$")
_NINJA_STEP_RE = re.compile(r"^\[(\d+)/(\d+)\]\s*(.*)$")
_UNIT_MULTIPLIERS = {
    "kb": 1_000, "kib": 1024, "mb": 1_000_000, "mib": 1024**2, "gb": 1_000_000_000, "gib": 1024**3,
}


def parse_setup_line(
    line: str, current_stage: str, current_step: int | None, emitter: ProgressEmitter
) -> tuple[str, int | None]:
    stripped = line.strip()
    if not stripped:
        return current_stage, current_step
    base_step = 4 if (current_step or 0) >= 4 else 3

    if (m := _STEP_RE.match(stripped)) is not None:
        step_num, title = int(m.group(1)), m.group(2).strip()
        is_model_dl = step_num == 5 or ("download" in title.lower() and (step_num >= 5 or "model" in title.lower()))
        if is_model_dl:
            next_stage, outer_step = "downloading_model", 4
        elif step_num >= 6 or current_stage in ("downloading_model", "verifying") or base_step >= 4:
            next_stage, outer_step = "verifying", 4
        else:
            next_stage, outer_step = "setup_engine", 3
        emitter.update(next_stage, 0, None, step=outer_step, step_total=4, detail=f"Step {step_num}: {title}", force=True)
        return next_stage, outer_step

    if (m := _DOWNLOAD_LINE_RE.match(stripped)) is not None:
        mult = _UNIT_MULTIPLIERS[m.group(4).lower()]
        have_bytes, raw_total = int(float(m.group(2)) * mult), int(float(m.group(3)) * mult)
        dl_stage = "downloading_model" if (current_stage == "downloading_model" or base_step >= 4) else "setup_engine"
        outer_step = 4 if dl_stage == "downloading_model" else 3
        emitter.update(
            dl_stage, have_bytes, raw_total if raw_total > 0 else None,
            step=outer_step, step_total=4, percent=float(m.group(5)), detail=m.group(1).strip(),
        )
        return dl_stage, outer_step

    if base_step >= 4 and (m := _DOWNLOAD_UNKNOWN_TOTAL_RE.match(stripped)) is not None:
        if (label := m.group(1).strip()).lower() not in _NON_DOWNLOAD_SIZE_LABELS:
            have_bytes = int(float(m.group(2)) * _UNIT_MULTIPLIERS[m.group(3).lower()])
            emitter.update("downloading_model", have_bytes, None, step=4, step_total=4, detail=label)
            return "downloading_model", 4

    if (m := _CMAKE_PCT_RE.match(stripped)) is not None:
        stage = current_stage if base_step >= 4 else "setup_engine"
        emitter.update(stage, 0, None, step=base_step, step_total=4, percent=float(m.group(1)), detail=m.group(2).strip() or stripped)
        return stage, base_step

    if (m := _NINJA_STEP_RE.match(stripped)) is not None and (total := int(m.group(2))) > 0:
        stage = current_stage if base_step >= 4 else "setup_engine"
        emitter.update(
            stage, 0, None, step=base_step, step_total=4,
            percent=(100.0 * int(m.group(1))) / total, detail=m.group(3).strip() or stripped,
        )
        return stage, base_step

    if current_stage == "downloading_model":
        lower = stripped.lower()
        if lower.startswith(("checking ", "verifying ")) or "sha-256" in lower or "sha256" in lower:
            emitter.update("verifying", 0, None, step=4, step_total=4, detail=stripped, force=True)
            return "verifying", 4

    if current_stage in ("setup_engine", "verifying") and any(ch.isalnum() for ch in stripped):
        emitter.update(current_stage, 0, None, step=base_step, step_total=4, detail=stripped, force=False)
        return current_stage, base_step

    return current_stage, current_step


def _as_non_negative_int(value: object) -> int | None:
    if isinstance(value, bool):
        return None
    if isinstance(value, int):
        return value if value >= 0 else None
    if isinstance(value, float) and math.isfinite(value) and value >= 0:
        return int(value)
    return None


def _first_int(payload: dict, *keys: str) -> int | None:
    for key in keys:
        if (val := _as_non_negative_int(payload.get(key))) is not None:
            return val
    return None


def _text_field(payload: dict, *keys: str) -> str:
    for key in keys:
        if isinstance(val := payload.get(key), str) and (clean := val.strip()):
            return clean
    return ""


@dataclass(frozen=True)
class JsonlParseResult:
    stage: str
    step: int | None
    matched: bool
    error_detail: str | None = None
    error_meta: JSONRecord | None = None
    run_config: str | None = None


def parse_setup_jsonl_line(
    line: str, current_stage: str, current_step: int | None,
    emitter: ProgressEmitter, *, step_total: int = 3,
) -> JsonlParseResult:
    """Parse one `setup.py --output jsonl` line into structured progress/error/config state."""
    stripped = line.strip()
    if not stripped.startswith("{"):
        return JsonlParseResult(current_stage, current_step, False)
    try:
        payload = json.loads(stripped)
    except ValueError:
        return JsonlParseResult(current_stage, current_step, False)
    if not isinstance(payload, dict) or not isinstance(payload.get("event"), str):
        return JsonlParseResult(current_stage, current_step, False)

    event = payload["event"].strip().lower()
    if event == "progress":
        done = _first_int(payload, "done_bytes", "done") or 0
        raw_total = _first_int(payload, "total_bytes", "total")
        total = raw_total if raw_total and raw_total > 0 else None
        dl_step = min(step_total, max(2, current_step or 2))
        emitter.update(
            "downloading_model", done, total, step=dl_step, step_total=step_total,
            percent=min(100.0, (100.0 * done) / total) if total is not None else None,
            detail=_text_field(payload, "label", "detail", "file") or None,
        )
        return JsonlParseResult("downloading_model", dl_step, True)

    if event == "step":
        title = _text_field(payload, "title", "detail", "message", "name")
        lower = title.lower()
        if any(tok in lower for tok in ("download", "model", "pack")):
            next_stage, next_step = "downloading_model", min(step_total, 2)
        elif any(tok in lower for tok in ("verify", "config", "ready")):
            next_stage, next_step = "verifying", step_total
        else:
            next_stage, next_step = "setup_engine", min(step_total, 2)
        emitter.update(next_stage, 0, None, step=next_step, step_total=step_total, detail=title or None, force=True)
        return JsonlParseResult(next_stage, next_step, True)

    if event == "error":
        msg = _text_field(payload, "message", "detail", "error", "reason")
        hint = _text_field(payload, "hint", "next")
        combined = f"{msg} ({hint})" if msg and hint else (msg or hint or "polystrata_setup_failed")
        meta: dict[str, object] = {}
        if kind := _text_field(payload, "kind"):
            meta["error_kind"] = kind
        if err_path := _text_field(payload, "path"):
            meta["path"] = err_path
        if (free_b := _as_non_negative_int(payload.get("free_bytes"))) is not None:
            meta["free_bytes"] = free_b
        if (needed_b := _as_non_negative_int(payload.get("needed_bytes"))) is not None:
            meta["needed_bytes"] = meta["required_bytes"] = needed_b
        return JsonlParseResult(current_stage, current_step, True, error_detail=combined, error_meta=meta or None)

    if event == "done":
        detail = _text_field(payload, "message", "detail", "title")
        emitter.update("verifying", 0, None, step=step_total, step_total=step_total, detail=detail or "PolyStrata setup finished", force=True)
        return JsonlParseResult("verifying", step_total, True, run_config=_text_field(payload, "run_config") or None)

    if event in ("ok", "warning") and (detail := _text_field(payload, "message", "detail", "title")):
        emitter.update(current_stage, 0, None, step=current_step, step_total=step_total, detail=detail, force=False)
    return JsonlParseResult(current_stage, current_step, True)
