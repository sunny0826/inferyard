"""Bounded, non-mutating capability discovery for unpatched release binaries."""

from __future__ import annotations

import asyncio
import time
from typing import TYPE_CHECKING

import httpx

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

from inferyard.adapters.http_stream import read_bounded_bytes
from inferyard.adapters.lab_generation import GenerationDecoder
from inferyard.contracts.json_digest import is_finite, is_nonneg_int
from inferyard.contracts.lab_observation import ObservationTracker, parse_identity
from inferyard.contracts.lab_observation_json import PROTOCOL, LabProtocolError, load_strict
from inferyard.errors import PreflightError

PATHS = ("/lab/v1/identity", "/lab/v1/lifecycle", "/health", "/v1/models", "/slots", "/metrics", "/props")


class NativeObservation:
    observation_mode = None

    async def discover(self, config):
        matrix, raw_identity = {}, None
        required = config["engine"].get("observation_mode", "auto") == "lab_required"
        for path in PATHS:
            if path == "/lab/v1/lifecycle" and self.binding is None and required:
                raise PreflightError("lab_contract_http_error: required_lab_observation_unavailable")
            record = await self.inspect_endpoint(path, deadline=time.monotonic() + 5)
            if path == "/lab/v1/identity" and record["available"] is True:
                raw_identity = record["body"]
                try:
                    claimed = load_strict(raw_identity.encode(), "lab_invalid_identity")
                    if isinstance(claimed, dict) and claimed.get("protocol") == PROTOCOL and claimed.get("engine") != self.engine_id:
                        raise PreflightError("lab_engine_mismatch")
                    self.binding = parse_identity(raw_identity.encode(), expected_engine=self.engine_id)
                    self.tracker = ObservationTracker(self.binding["server_instance_id"])
                except LabProtocolError:
                    pass
            matrix[path] = record
        if raw_identity is not None:
            try:
                value = parse_identity(raw_identity.encode(), expected_engine=self.engine_id)
                self.binding, self.tracker = value, ObservationTracker(value["server_instance_id"])
                self.observation_mode = (
                    "lab" if all(value["capabilities"].values()) and matrix["/lab/v1/lifecycle"]["available"] is True else "native"
                )
            except LabProtocolError as exc:
                if required:
                    raise PreflightError(str(exc)) from exc
                matrix["/lab/v1/identity"].update(available=None, missing_reason=str(exc))
        self.observation_mode = self.observation_mode or "native"
        if required and (self.observation_mode != "lab" or not all(self.binding["capabilities"].values())):
            raise PreflightError("lab_required_capability_missing")
        self.capability_evidence = {
            "mode": self.observation_mode,
            "engine": self.engine_id,
            "generation": "/v1/chat/completions",
            "endpoints": matrix,
            "request_id_scope": "engine" if self.observation_mode == "lab" else "client_only",
            "native_cancel": {"value": None, "missing_reason": "request_cancel_endpoint_not_discovered"},
            "process_evidence": "Windows PID/FILETIME/exe/argv/cwd/assets; not engine drain proof",
        }
        return self.capability_evidence

    async def inspect_endpoint(self, path, *, deadline):
        status = body = reason = None
        try:
            async with asyncio.timeout_at(deadline):
                headers = self.headers() if self.binding is not None else {}
                async with self.client.stream("GET", path, headers=headers) as result:
                    status = result.status_code
                    raw = await read_bounded_bytes(
                        result, 2 * 1024**2, too_large_error=PreflightError("native_observation_size"), deadline=deadline,
                    )
                    if status == 200:
                        body = self.redactor.clean(raw.decode("utf-8"))
                    else:
                        reason = f"http_{status}"
        except TimeoutError, httpx.HTTPError, UnicodeError, PreflightError:
            reason = "native_observation_unavailable"
        return {"available": True if body is not None else None, "missing_reason": reason, "status_code": status, "body": body}

    async def wait_ready(self, seconds=5, observe=None):
        deadline = time.monotonic() + seconds
        snapshots = {
            p: await self.inspect_endpoint(p, deadline=deadline)
            for p in ("/health", "/v1/models", "/slots", "/metrics")
            if self.capability_evidence["endpoints"][p]["available"] is True
        }
        if observe:
            observe("unknown", {"signals": snapshots, "scope": "native_endpoints", "missing_reason": "native_lifecycle_unavailable", "cancellation": getattr(self, "native_cancellation", None)})
        return not self.native_uncertain

    def native_budget(self, config):
        return {
            "input_tokens": None, "output_budget": config["generation"]["max_tokens"],
            "template_prompt_sha256": None, "source": None, "verification": "not_observed",
            "missing_reason": "exact_template_budget_unavailable",
        }

    def native_parameters(self, config):
        return {
            "parameters": {
                k: {"requested": v, "effective": None, "source": None, "verification": "not_observed", "missing_reason": "effective_parameter_unavailable"}
                for k, v in config["generation"].items()
            },
            "template_count_matches_usage": None,
            "missing_reason": "exact_template_budget_unavailable",
        }


def _omlx_cached_tokens(details: JSONValue) -> int | None:
    if details is None:
        return 0
    if not isinstance(details, dict):
        return None
    val = details.get("cached_tokens")
    cached = 0 if val is None else val
    return cached if is_nonneg_int(cached) else None


def _nonneg_float(val: JSONValue, *, default: float | None = None) -> float | None:
    if val is None:
        return default
    if not is_finite(val) or val < 0:
        return None
    return float(val)


def _optional_nonneg_float(usage: JSONRecord, key: str) -> tuple[bool, float | None]:
    raw = usage.get(key)
    if raw is None:
        return True, None
    val = _nonneg_float(raw)
    return val is not None, val


def _extract_omlx_timings(usage: JSONRecord) -> JSONRecord | None:
    omlx_keys = {"generation_duration", "generation_tokens_per_second", "prompt_tokens_per_second"}
    if not (omlx_keys & usage.keys()):
        return None
    prompt_tokens, completion_tokens = usage.get("prompt_tokens"), usage.get("completion_tokens")
    if not is_nonneg_int(prompt_tokens) or not is_nonneg_int(completion_tokens):
        return None
    cached = _omlx_cached_tokens(usage.get("prompt_tokens_details"))
    prompt_dur = _nonneg_float(usage.get("prompt_eval_duration"), default=0.0)
    gen_dur = _nonneg_float(usage.get("generation_duration"), default=0.0)
    if cached is None or prompt_dur is None or gen_dur is None:
        return None
    prompt_tps_ok, prompt_tps = _optional_nonneg_float(usage, "prompt_tokens_per_second")
    gen_tps_ok, gen_tps = _optional_nonneg_float(usage, "generation_tokens_per_second")
    if not prompt_tps_ok or not gen_tps_ok:
        return None
    return {
        "cache_n": cached,
        "prompt_n": max(prompt_tokens - cached, 0),
        "predicted_n": completion_tokens,
        "prompt_ms": prompt_dur * 1000.0,
        "predicted_ms": gen_dur * 1000.0,
        "prompt_per_second": prompt_tps,
        "predicted_per_second": gen_tps,
    }


class OpenAIGenerationDecoder(GenerationDecoder):
    timings: JSONRecord | None = None

    def _check_ids(self, payload: JSONRecord) -> None:
        if isinstance(raw_timings := payload.get("timings"), dict):
            self.timings = raw_timings
        elif isinstance(usage := payload.get("usage"), dict):
            if extracted := _extract_omlx_timings(usage):
                self.timings = extracted

    def _accept_message(self, message: JSONRecord, observed_ns: int) -> None:
        if "reasoning_content" in message and message.get("reasoning") is None:
            message = {**message, "reasoning": message["reasoning_content"]}
        return super()._accept_message(message, observed_ns)

    def _accept_chunk_choice(self, choice: JSONRecord, observed_ns: int) -> None:
        delta = choice.get("delta")
        if isinstance(delta, dict) and "reasoning_content" in delta and delta.get("reasoning") is None:
            choice = {**choice, "delta": {**delta, "reasoning": delta["reasoning_content"]}}
        return super()._accept_chunk_choice(choice, observed_ns)
