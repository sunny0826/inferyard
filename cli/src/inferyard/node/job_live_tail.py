"""Incremental JSONL tailer converting run events.jsonl and memory.jsonl into Studio progress."""

from __future__ import annotations

import json
from pathlib import Path

from inferyard.node._common import read_json_dict

MAX_LIVE_CASE_RESPONSE_BYTES = 512 * 1024
RESOURCE_WINDOW = 600
_ALLOWED_METRICS = frozenset(
    {"system_mem_available", "service_rss", "service_gpu_memory", "temperature", "service_cpu_ticks"}
)
_CPU_MATCH_KEYS = (
    "collector", "clock_id", "source", "server_pid", "process_start_ticks", "boot_id", "clock_ticks_per_second"
)
_SOURCE_FIELDS = ("metric", "collector", "name", "clock_id", "unit", "semantics")


def _source_key(src: dict) -> tuple[str, ...]:
    return tuple(str(src.get(k) or "") for k in _SOURCE_FIELDS)


def _new_case_row(cid: str, *, state: str = "pending", started_at: str | None = None, prompt: str | None = None, ref: str | None = None) -> dict:
    row: dict = {
        "case_id": cid, "plan_index": None, "state": state, "category": None,
        "quality_state": None, "started_at": started_at, "finished_at": None,
        "duration_ms": None, "error_category": None,
    }
    if prompt is not None:
        row["prompt"] = prompt
    if ref is not None:
        row["reference_answer"] = ref
    return row


def _read_jsonl_lines(path: Path, offset: int) -> tuple[list[dict], int]:
    if not path.is_file():
        return [], offset
    try:
        with path.open("rb") as stream:
            stream.seek(offset)
            chunk = stream.read()
    except OSError:
        return [], offset
    if not chunk or (last_nl := chunk.rfind(b"\n")) < 0:
        return [], offset
    complete = chunk[: last_nl + 1]
    records: list[dict] = []
    for raw_line in complete.splitlines():
        if not (raw_line := raw_line.strip()):
            continue
        try:
            parsed = json.loads(raw_line.decode("utf-8"))
        except (UnicodeDecodeError, ValueError):
            continue
        if isinstance(parsed, dict):
            records.append(parsed)
    return records, offset + len(complete)


def _payload(inputs_doc: dict, name: str) -> dict:
    docs = inputs_doc.get("documents")
    entry = docs.get(name) if isinstance(docs, dict) else None
    inner = entry.get("payload") if isinstance(entry, dict) else None
    return inner if isinstance(inner, dict) else {}


def _cpu_percent(current: dict, previous: dict | None, max_gap_ns: int) -> tuple[float | None, str | None]:
    if isinstance(reason := current.get("missing_reason"), str) and reason:
        return None, reason
    if previous is None or previous.get("missing_reason") is not None or previous.get("value") is None:
        return None, "baseline_required"
    if any(current.get(k) is None or current.get(k) != previous.get(k) for k in _CPU_MATCH_KEYS):
        return None, "source_changed"
    val, old_val, hz = current.get("value"), previous.get("value"), current.get("clock_ticks_per_second")
    start, end = current.get("read_started_ns"), current.get("read_finished_ns")
    old_start, old_end = previous.get("read_started_ns"), previous.get("read_finished_ns")
    nums = (val, old_val, hz, start, end, old_start, old_end)
    if any(not isinstance(x, (int, float)) or isinstance(x, bool) for x in nums) or hz <= 0:
        return None, "invalid_counter"
    if end < start or old_end < old_start or start < old_end:
        return None, "overlapping_counter_reads"
    if val < old_val:
        return None, "counter_reset"
    raw_cur = current.get("raw_cpu") if isinstance(current.get("raw_cpu"), dict) else {}
    raw_prev = previous.get("raw_cpu") if isinstance(previous.get("raw_cpu"), dict) else {}
    for key in ("user_ticks", "system_ticks"):
        cur_t, prev_t = raw_cur.get(key), raw_prev.get(key)
        if not isinstance(cur_t, (int, float)) or not isinstance(prev_t, (int, float)):
            return None, "invalid_counter"
        if cur_t < prev_t:
            return None, "counter_reset"
    delta_ns = (start + end - old_start - old_end) / 2.0
    if delta_ns <= 0 or delta_ns > max_gap_ns:
        return None, "sampling_gap"
    return float((val - old_val) / hz / (delta_ns / 1e9) * 100.0), None


class LiveRunTailer:
    """Tracks one active run directory and emits Studio-compatible RunProgress & ResourceSample."""

    def __init__(self, run_dir: Path):
        self.run_dir, self.run_id = run_dir, run_dir.name
        self.events_offset = self.memory_offset = 0
        self.max_gap_ns = int(2e9)
        self.case_prompts: dict[str, str] = {}
        self.case_refs: dict[str, str] = {}
        self.requests: dict[str, int] = {}
        self.partials: dict[str, list[str]] = {}
        self.partial_bytes: dict[str, int] = {}
        self.cpu_previous: dict[tuple[str, ...], dict] = {}
        self.stop_reason: str | None = None
        self.progress: dict = {
            "phase": None, "done": 0, "total": None, "current_case_id": None, "last_seq": 0, "cases": []
        }
        self._inputs_loaded = False
        self._try_load_inputs()

    def _try_load_inputs(self) -> None:
        if self._inputs_loaded or (inputs_doc := read_json_dict(self.run_dir / "inputs.json")) is None:
            return
        self._inputs_loaded = True
        cfg = _payload(inputs_doc, "config")
        telemetry = cfg.get("telemetry") if isinstance(cfg.get("telemetry"), dict) else {}
        interval_ms = telemetry.get("interval_ms")
        if isinstance(interval_ms, (int, float)) and not isinstance(interval_ms, bool) and interval_ms > 0:
            self.max_gap_ns = int(interval_ms * 2 * 1_000_000)

        for case in _payload(inputs_doc, "bundle").get("cases") or ():
            if not isinstance(case, dict) or not isinstance(cid := case.get("case_id"), str) or not cid:
                continue
            if isinstance(prompt := case.get("prompt"), str) and prompt:
                self.case_prompts[cid] = prompt
            if case.get("category") not in ("performance", "svg") and isinstance(ref := case.get("reference_answer"), str) and ref:
                self.case_refs[cid] = ref

        case_ids = _payload(inputs_doc, "selection").get("case_ids")
        if isinstance(case_ids, list) and not self.progress["cases"]:
            valid_ids = [cid for cid in case_ids if isinstance(cid, str) and cid]
            self.progress["total"] = len(valid_ids)
            self.progress["cases"] = [
                _new_case_row(cid, prompt=self.case_prompts.get(cid), ref=self.case_refs.get(cid))
                for cid in valid_ids
            ]

    def poll(self) -> tuple[bool, dict, list[dict]]:
        """Read newly appended JSONL lines; return (changed, progress_snapshot, new_resources)."""
        self._try_load_inputs()
        ev_rows, self.events_offset = _read_jsonl_lines(self.run_dir / "events.jsonl", self.events_offset)
        mem_rows, self.memory_offset = _read_jsonl_lines(self.run_dir / "memory.jsonl", self.memory_offset)
        if not ev_rows and not mem_rows:
            return False, self._snapshot_progress(), []
        if ev_rows:
            self._apply_events(ev_rows)
        return True, self._snapshot_progress(), (self._parse_resources(mem_rows) if mem_rows else [])

    def _apply_events(self, rows: list[dict]) -> None:
        cases: list[dict] = self.progress["cases"]
        for row in rows:
            if isinstance(seq := row.get("seq"), int):
                self.progress["last_seq"] = seq
            if isinstance(phase := row.get("phase"), str) and phase:
                self.progress["phase"] = phase
            utc = row.get("utc") if isinstance(row.get("utc"), str) and row.get("utc") else None
            req_id = str(row.get("request_id") or "")
            data = row.get("data") if isinstance(row.get("data"), dict) else {}
            etype = row.get("event_type")

            if etype == "request_started":
                if not (cid := str(data.get("case_id") or "")):
                    continue
                idx = next((j for j, c in enumerate(cases) if c["case_id"] == cid), -1)
                if idx < 0:
                    idx = len(cases)
                    cases.append(_new_case_row(cid, state="running", started_at=utc))
                self.requests[req_id] = idx
                self.partials.pop(req_id, None)
                self.partial_bytes.pop(req_id, None)
                item = cases[idx]
                pidx = data.get("plan_index")
                item.update(state="running", started_at=utc, plan_index=int(pidx) if isinstance(pidx, (int, float)) else None)
                if "prompt" not in item and cid in self.case_prompts:
                    item["prompt"] = self.case_prompts[cid]
                if "reference_answer" not in item and cid in self.case_refs:
                    item["reference_answer"] = self.case_refs[cid]
                self.progress["current_case_id"] = cid
            elif etype == "content":
                idx = self.requests.get(req_id, -1)
                chunk = data.get("text")
                if idx < 0 or not isinstance(chunk, str) or not chunk:
                    continue
                used = self.partial_bytes.get(req_id, 0)
                if used < MAX_LIVE_CASE_RESPONSE_BYTES:
                    encoded = chunk.encode("utf-8")[: MAX_LIVE_CASE_RESPONSE_BYTES - used]
                    self.partials.setdefault(req_id, []).append(encoded.decode("utf-8", errors="ignore"))
                    self.partial_bytes[req_id] = used + len(encoded)
                if joined := "".join(self.partials.get(req_id, ())):
                    cases[idx]["response"] = joined
            elif etype == "request_finished":
                if (idx := self.requests.get(req_id, -1)) < 0:
                    continue
                item = cases[idx]
                err_cat = data.get("error_category")
                item.update(
                    state=str(data.get("execution_state") or ""),
                    finished_at=utc,
                    error_category=err_cat if isinstance(err_cat, str) and err_cat else None,
                )
                content = data.get("content")
                partial_text = "".join(self.partials.pop(req_id, ()))
                self.partial_bytes.pop(req_id, None)
                if isinstance(content, str) and content:
                    item["response"] = content
                elif partial_text:
                    item["response"] = partial_text
                else:
                    item.pop("response", None)
                t_send, t_term = data.get("t_send_ns"), data.get("t_terminal_ns")
                if isinstance(t_send, (int, float)) and isinstance(t_term, (int, float)) and t_term >= t_send:
                    item["duration_ms"] = float((t_term - t_send) / 1e6)
                self.progress["current_case_id"] = None
            elif etype == "score" and (idx := self.requests.get(req_id, -1)) >= 0:
                cat, qstate = data.get("category"), data.get("quality_state")
                cases[idx]["category"] = cat if isinstance(cat, str) and cat else None
                cases[idx]["quality_state"] = qstate if isinstance(qstate, str) and qstate else None
            elif etype == "run_stopped":
                reason = data.get("reason")
                self.stop_reason = reason if isinstance(reason, str) and reason else None

        self.progress["done"] = sum(
            1 for c in cases if c.get("state") in ("completed", "failed", "cancelled", "invalid")
        )

    def _parse_resources(self, rows: list[dict]) -> list[dict]:
        points: list[dict] = []
        for row in rows:
            metric = str(row.get("metric_name") or "")
            if metric not in _ALLOWED_METRICS or (metric == "service_cpu_ticks" and row.get("capture") != "periodic"):
                continue
            start, end = row.get("read_started_ns"), row.get("read_finished_ns")
            if (
                not isinstance(start, (int, float)) or not isinstance(end, (int, float))
                or isinstance(start, bool) or isinstance(end, bool) or start < 0 or end < start
            ):
                continue
            source = {
                "metric": metric, "collector": str(row.get("collector") or ""),
                "name": str(row.get("source") or ""), "clock_id": str(row.get("clock_id") or ""),
                "unit": str(row.get("unit") or ""), "semantics": str(row.get("semantics") or ""),
            }
            raw_val = row.get("value")
            value = float(raw_val) if isinstance(raw_val, (int, float)) and not isinstance(raw_val, bool) else None
            missing = row["missing_reason"] if isinstance(row.get("missing_reason"), str) and row.get("missing_reason") else None
            if metric == "service_cpu_ticks":
                src_key = _source_key(source)
                prev = self.cpu_previous.get(src_key)
                self.cpu_previous[src_key] = row
                value, missing = _cpu_percent(row, prev, self.max_gap_ns)
                source["metric"], source["unit"] = "service_cpu_percent", "%"
            if missing is not None:
                value = None
            phase = str(row.get("phase") or "")
            if (
                phase == "baseline" and self.progress["done"] == 0 and self.progress["current_case_id"] is None
                and self.stop_reason is None and self.progress["phase"] not in ("formal", "finalizing")
            ):
                self.progress["phase"] = "baseline"
            req_id = row.get("request_id")
            points.append({
                "source": source, "seq": int(row.get("seq", 0)), "utc": str(row.get("utc") or ""),
                "read_started_ns": int(start), "read_finished_ns": int(end), "phase": phase,
                "request_id": req_id if isinstance(req_id, str) and req_id else None,
                "value": value, "missing_reason": missing,
            })
        return points

    def _snapshot_progress(self) -> dict:
        return {**self.progress, "cases": [dict(c) for c in self.progress["cases"]]}


def append_rolling_resources(existing: list[dict], new_points: list[dict]) -> list[dict]:
    """Keep at most RESOURCE_WINDOW points per ResourceSource, matching Studio Go."""
    combined = [*existing, *new_points]
    counts: dict[tuple[str, ...], int] = {}
    keep = [False] * len(combined)
    for idx in range(len(combined) - 1, -1, -1):
        key = _source_key(combined[idx].get("source") or {})
        counts[key] = counts.get(key, 0) + 1
        keep[idx] = counts[key] <= RESOURCE_WINDOW
    return [pt for idx, pt in enumerate(combined) if keep[idx]]
