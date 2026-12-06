"""Bounded, local-only diagnostic transport for externally managed inference engines."""

from __future__ import annotations

import asyncio
import math
import re
import time
from contextlib import asynccontextmanager

import httpx

from inferyard.adapters.http_stream import SSEDecoder, loopback_client, read_bounded_bytes
from inferyard.contracts.json_digest import is_finite, is_nonneg_int
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.identity import resolve_loopback_origin

MAX_RESPONSE_BYTES = 8 * 1024**2
INSPECTION_TIMEOUT_SECONDS = 10.0
COMMON_METRICS = {
    "llama-cpp": ("llamacpp:requests_processing", "llamacpp:requests_deferred"),
    "mlx-lm": ("engine_fit:num_requests_running", "engine_fit:num_requests_waiting", "engine_fit:poisoned"),
}
_METRICS = {"vllm": ("vllm:num_requests_running", "vllm:num_requests_waiting"), **COMMON_METRICS}
_OPTIONAL_METRICS = {"vllm": ("vllm:num_requests_swapped",)}
_LABEL = re.compile(r'\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*=\s*"((?:[^"\\\n]|\\[\\"n])*)"\s*')
_SAMPLE = re.compile(r"([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{(.*)\})?[ \t]+(\S+)(?:[ \t]+(\S+))?")
_SEMVER_RE = r"[0-9][A-Za-z0-9.+_-]{0,127}"


class FitTransportError(RuntimeError):
    """A stable reason only; remote bodies and exception details are never included."""

    def __init__(self, reason: str):
        self.reason = reason
        super().__init__(reason)


def common_service(engine, payload, served_model, error):
    """Persist only documented version fields, never the complete props response."""
    if engine == "llama-cpp":
        version, pattern, source = payload.get("build_info"), r"b[0-9]{1,12}-(?:[a-fA-F0-9]{7,40}|unknown)", "/props"
    else:
        if payload.get("engine_fit_protocol") != "mlx-lm.v1":
            raise error("mlx_service_protocol_unverified")
        version, pattern, source = payload.get("version"), _SEMVER_RE, "/version"
    if not isinstance(version, str) or not re.fullmatch(pattern, version):
        raise error("engine_version_unverified")
    return {"engine": engine, "version": version, "served_model": served_model, "version_source": source}


def observer_service(value, served_model, error):
    expected = {
        "engine": "lmstudio", "version": None, "served_model": served_model,
        "version_source": "not_exposed", "version_missing_reason": "lmstudio_service_version_not_exposed",
    }
    if value != expected:
        raise error("lmstudio_service_unverified")
    return expected


def observer_idle(value, served_model, error):
    if (
        not isinstance(value, dict) or set(value) != {"idle", "source", "values"}
        or type(value["idle"]) is not bool or value["source"] != "lms:ps"
        or not isinstance(value["values"], list) or len(value["values"]) != 2
    ):
        raise error("lmstudio_idle_unverified")
    observed = {}
    for sample in value["values"]:
        if (
            not isinstance(sample, dict) or set(sample) != {"metric", "labels", "value"}
            or sample["metric"] not in ("lmstudio:queued", "lmstudio:active")
            or sample["metric"] in observed or sample["labels"] != {"instance": served_model}
            or not is_nonneg_int(sample["value"], maximum=1 if sample["metric"] == "lmstudio:active" else None)
        ):
            raise error("lmstudio_idle_unverified")
        observed[sample["metric"]] = sample["value"]
    idle = all(c == 0 for c in observed.values())
    if value["idle"] is not idle:
        raise error("lmstudio_idle_unverified")
    return {
        "idle": idle, "source": "lms:ps",
        "values": [{"metric": n, "labels": {"instance": served_model}, "value": c} for n, c in sorted(observed.items())],
    }


def parse_json_body(text: str) -> dict:
    try:
        value = strict_json_loads(text)
        pending = [value]
        while pending:
            item = pending.pop()
            if isinstance(item, str):
                item.encode("utf-8", "strict")
            elif isinstance(item, dict):
                pending.extend((*item.keys(), *item.values()))
            elif isinstance(item, list):
                pending.extend(item)
    except ContractError, ValueError:
        raise FitTransportError("invalid_json") from None
    if not isinstance(value, dict):
        raise FitTransportError("invalid_json_object")
    if "error" in value:
        raise FitTransportError("service_error")
    return value


def _labels(raw: str | None) -> tuple:
    values, remaining = {}, raw or ""
    while remaining.strip():
        match = _LABEL.match(remaining)
        if not match or match[1] in values:
            raise FitTransportError("invalid_metrics_labels")
        values[match[1]] = re.sub(r'\\([\\"n])', lambda m: "\n" if m[1] == "n" else m[1], match[2])
        remaining = remaining[match.end() :]
        if remaining:
            if not remaining.startswith(","):
                raise FitTransportError("invalid_metrics_labels")
            remaining = remaining[1:]
    return tuple(sorted(values.items()))


def _idle_metrics(engine: str, text: str) -> dict:
    required = _METRICS[engine]
    relevant = required + _OPTIONAL_METRICS.get(engine, ())
    samples, label_sets = {}, {name: set() for name in relevant}
    for line in text.splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        prefix = re.match(r"[a-zA-Z_:][a-zA-Z0-9_:]*", line)
        if not prefix or prefix[0] not in relevant:
            continue
        if not (match := _SAMPLE.fullmatch(line)):
            raise FitTransportError("invalid_metrics_sample")
        name, raw_labels, raw_value, ts = match.groups()
        labels = _labels(raw_labels)
        if (name, labels) in samples:
            raise FitTransportError("duplicate_metrics_series")
        try:
            val = float(raw_value)
            valid_time = ts is None or math.isfinite(float(ts))
        except ValueError:
            raise FitTransportError("invalid_metrics_value") from None
        if not math.isfinite(val) or val < 0 or not val.is_integer() or not valid_time:
            raise FitTransportError("invalid_metrics_value")
        samples[(name, labels)] = val
        label_sets[name].add(labels)
    if any(not label_sets[n] for n in required):
        raise FitTransportError("missing_idle_metrics")
    if any(label_sets[n] != label_sets[required[0]] for n in required[1:]):
        raise FitTransportError("incomplete_idle_metrics_series")
    return {
        "idle": all(v == 0 for v in samples.values()),
        "source": "/metrics",
        "values": [{"metric": n, "labels": dict(lbls), "value": v} for (n, lbls), v in sorted(samples.items())],
    }


class _StreamState:
    def __init__(self, started_ns: int):
        self.started_ns, self.first_ns, self.finish_reason, self.usage = started_ns, None, None, None
        self.text, self.done = [], False

    def accept(self, data: str):
        if self.done:
            raise FitTransportError("event_after_done")
        if data == "[DONE]":
            if self.finish_reason is None:
                raise FitTransportError("missing_finish_reason")
            self.done = True
            return
        event = parse_json_body(data)
        usage = event.get("usage")
        if usage is not None:
            keys = ("prompt_tokens", "completion_tokens", "total_tokens")
            if not isinstance(usage, dict) or any((v := usage.get(k)) is not None and not is_nonneg_int(v) for k in keys):
                raise FitTransportError("invalid_usage")
            if all(usage.get(k) is not None for k in keys) and usage["total_tokens"] != usage["prompt_tokens"] + usage["completion_tokens"]:
                raise FitTransportError("inconsistent_usage")
            obs = {k: usage.get(k) for k in ("prompt_tokens", "completion_tokens")}
            if self.usage is not None and self.usage != obs:
                raise FitTransportError("inconsistent_usage")
            self.usage = obs
        choices = event.get("choices")
        if not isinstance(choices, list) or len(choices) > 1:
            raise FitTransportError("invalid_choices")
        if not choices:
            if usage is None:
                raise FitTransportError("empty_stream_event")
            return
        choice = choices[0]
        if not isinstance(choice, dict) or type(choice.get("index")) is not int or choice["index"] != 0:
            raise FitTransportError("invalid_choice_index")
        if self.finish_reason is not None:
            raise FitTransportError("choice_after_finish")
        delta = choice.get("delta")
        if not isinstance(delta, dict):
            raise FitTransportError("invalid_delta")
        if any(delta.get(k) is not None and not isinstance(delta[k], str) for k in ("content", "reasoning_content", "reasoning")):
            raise FitTransportError("invalid_content")
        if delta.get("tool_calls") or delta.get("function_call"):
            raise FitTransportError("unsupported_tool_response")
        if content := delta.get("content") or "":
            if self.first_ns is None:
                self.first_ns = time.monotonic_ns()
            self.text.append(content)
        if (finish := choice.get("finish_reason")) is not None:
            if finish not in ("stop", "length"):
                raise FitTransportError("unsupported_finish_reason")
            self.finish_reason = finish

    def result(self) -> dict:
        if not self.done:
            raise FitTransportError("missing_done")
        usage = self.usage or {"prompt_tokens": None, "completion_tokens": None}
        missing = ("endpoint_usage_missing" if self.usage is None else "endpoint_usage_incomplete") if any(v is None for v in usage.values()) else None
        return {
            "text": "".join(self.text),
            "finish_reason": self.finish_reason,
            "elapsed_ms": (time.monotonic_ns() - self.started_ns) / 1e6,
            "first_content_ms": None if self.first_ns is None else (self.first_ns - self.started_ns) / 1e6,
            **usage,
            "usage_missing_reason": missing,
        }


async def _events(response):
    decoder = SSEDecoder(
        max_buffer_bytes=MAX_RESPONSE_BYTES, error_cls=FitTransportError,
        too_large_reason="response_too_large", incomplete_reason="incomplete_sse_event",
        invalid_field_reason="invalid_sse_field", allowed_prefixes=(":", "event:", "id:", "retry:"),
        utf8_reason="invalid_utf8",
    )
    received = 0
    async for chunk in response.aiter_bytes():
        received += len(chunk)
        if received > MAX_RESPONSE_BYTES:
            raise FitTransportError("response_too_large")
        await asyncio.sleep(0)
        for event in decoder.feed(chunk):
            await asyncio.sleep(0)
            yield event
    decoder.finish()


class FitClient:
    def __init__(self, engine, origin, served_model, api_key=None, *, transport=None, observer=None):
        for bad, reason in (
            (engine == "ollama", "ollama_service_idle_observation_unavailable"),
            (engine not in (*_METRICS, "lmstudio"), "unsupported_engine"),
            (engine == "lmstudio" and (not callable(getattr(observer, "inspect", None)) or not callable(getattr(observer, "idle", None))), "lmstudio_observer_required"),
            (engine != "lmstudio" and observer is not None, "unexpected_engine_observer"),
            (not isinstance(served_model, str) or not served_model.strip(), "invalid_served_model"),
            (api_key is not None and (not isinstance(api_key, str) or not api_key or any(not 33 <= ord(c) <= 126 for c in api_key)), "invalid_api_key"),
        ):
            if bad:
                raise FitTransportError(reason)
        try:
            resolved, _, _ = resolve_loopback_origin(origin)
        except PreflightError, ValueError, OSError, TypeError, AttributeError:
            raise FitTransportError("invalid_loopback_origin") from None
        self.engine, self.served_model, self._observer = engine, served_model, observer
        self.origin, self._client = loopback_client(
            resolved, secret=api_key, transport=transport, extra_headers={"Accept-Encoding": "identity"}, resolve=False,
        )

    async def __aenter__(self):
        await self._client.__aenter__()
        return self

    async def __aexit__(self, *args):
        return await self._client.__aexit__(*args)

    @asynccontextmanager
    async def _response(self, method, path, timeout, **kwargs):
        deadline = time.monotonic() + timeout
        try:
            async with asyncio.timeout(timeout):
                async with self._client.stream(method, path, timeout=timeout, **kwargs) as resp:
                    if resp.status_code != 200:
                        raise FitTransportError("http_status_error")
                    if resp.headers.get("content-encoding", "identity").lower() != "identity":
                        raise FitTransportError("unsupported_content_encoding")
                    yield resp
                    if time.monotonic() > deadline:
                        raise FitTransportError("request_timeout")
        except TimeoutError, httpx.TimeoutException:
            raise FitTransportError("request_timeout") from None
        except httpx.HTTPError:
            raise FitTransportError("http_transport_error") from None

    async def _read(self, path, *, as_json=True):
        headers = {"Accept": "application/json" if as_json else "text/plain; version=0.0.4"}
        async with self._response("GET", path, INSPECTION_TIMEOUT_SECONDS, headers=headers) as resp:
            body = await read_bounded_bytes(
                resp, MAX_RESPONSE_BYTES, too_large_error=FitTransportError("response_too_large"), yield_each=True
            )
        try:
            text = body.decode("utf-8")
        except UnicodeError:
            raise FitTransportError("invalid_utf8") from None
        return parse_json_body(text) if as_json else text

    async def inspect(self) -> dict:
        models = (await self._read("/v1/models")).get("data")
        if not isinstance(models, list) or any(not isinstance(m, dict) or not isinstance(m.get("id"), str) for m in models):
            raise FitTransportError("invalid_models_response")
        ids = [m["id"] for m in models]
        if (ids.count(self.served_model) != 1) if self.engine == "lmstudio" else (ids != [self.served_model]):
            raise FitTransportError("served_model_unverified")
        if self.engine == "lmstudio":
            return observer_service(await self._observe("inspect"), self.served_model, FitTransportError)
        if self.engine in COMMON_METRICS:
            return common_service(self.engine, await self._read("/props" if self.engine == "llama-cpp" else "/version"), self.served_model, FitTransportError)
        version = (await self._read("/version")).get("version")
        if not isinstance(version, str) or not re.fullmatch(_SEMVER_RE, version):
            raise FitTransportError("engine_version_unverified")
        return {"engine": self.engine, "version": version, "served_model": self.served_model, "version_source": "/version"}

    async def idle(self) -> dict:
        if self.engine == "lmstudio":
            return observer_idle(await self._observe("idle"), self.served_model, FitTransportError)
        return _idle_metrics(self.engine, await self._read("/metrics", as_json=False))

    async def _observe(self, method):
        try:
            async with asyncio.timeout(INSPECTION_TIMEOUT_SECONDS):
                return await getattr(self._observer, method)()
        except TimeoutError:
            raise FitTransportError("request_timeout") from None
        except PreflightError, OSError, TypeError, ValueError:
            raise FitTransportError("lmstudio_observation_unavailable") from None

    async def complete(self, prompt, max_tokens, timeout_seconds) -> dict:
        if not isinstance(prompt, str) or not prompt.strip():
            raise FitTransportError("invalid_prompt")
        if type(max_tokens) is not int or max_tokens < 1:
            raise FitTransportError("invalid_max_tokens")
        if not is_finite(timeout_seconds) or timeout_seconds <= 0:
            raise FitTransportError("invalid_timeout")
        payload = {
            "model": self.served_model,
            "messages": [{"role": "user", "content": prompt}],
            "max_tokens": max_tokens,
            "temperature": 0,
            "stream": True,
            "stream_options": {"include_usage": True},
        }
        state = _StreamState(time.monotonic_ns())
        async with self._response(
            "POST", "/v1/chat/completions", timeout_seconds, json=payload, headers={"Accept": "text/event-stream"},
        ) as resp:
            if resp.headers.get("content-type", "").split(";")[0].strip() != "text/event-stream":
                raise FitTransportError("invalid_sse_content_type")
            async for data in _events(resp):
                state.accept(data)
        return state.result()
