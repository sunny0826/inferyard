"""Shared bounded loopback HTTP, SSE framing, emitter, and parameter-check helpers."""

from __future__ import annotations

import asyncio
import codecs
from dataclasses import dataclass, field
import math
import ssl
import time
from functools import cache

import httpx

from inferyard.errors import EvidenceError, PreflightError
from inferyard.platforms.identity import resolve_loopback_origin

GENERATION_NUMERIC_KEYS = (
    "seed", "temperature", "top_k", "top_p", "min_p", "presence_penalty", "repeat_penalty",
)


@cache
def shared_ssl_context() -> ssl.SSLContext:
    return ssl.create_default_context()


def loopback_client(
    origin: str, *, secret: str | None = None, transport=None,
    extra_headers: dict[str, str] | None = None, use_ssl_context: bool = False,
    resolve: bool = True,
) -> tuple[str, httpx.AsyncClient]:
    resolved = resolve_loopback_origin(origin)[0] if resolve else origin
    headers = {**(extra_headers or {}), **({"Authorization": f"Bearer {secret}"} if secret else {})}
    kw: dict = {
        "base_url": resolved, "trust_env": False, "follow_redirects": False,
        "timeout": None, "transport": transport, "headers": headers,
    }
    if transport is None:
        if resolved.startswith("http://"):
            kw["verify"] = False
        elif use_ssl_context:
            kw["verify"] = shared_ssl_context()
    return resolved, httpx.AsyncClient(**kw)


async def read_bounded_bytes(
    response, max_bytes: int, *, too_large_error, deadline: float | None = None, yield_each: bool = False
) -> bytes:
    raw = bytearray()
    async for chunk in response.aiter_bytes():
        raw.extend(chunk)
        if len(raw) > max_bytes:
            raise too_large_error
        if yield_each:
            await asyncio.sleep(0)
    if deadline is not None and time.monotonic() >= deadline:
        raise TimeoutError
    return bytes(raw)


class SSEDecoder:
    """Incremental strict-UTF-8 SSE data frame decoder with configurable limits."""

    def __init__(
        self, *, max_buffer_bytes: int = 8 * 1024**2, error_cls: type[Exception] = RuntimeError,
        too_large_reason: str = "sse_event_too_large",
        incomplete_reason: str = "incomplete_sse_event", invalid_field_reason: str | None = None,
        allowed_prefixes: tuple[str, ...] = (), utf8_reason: str | None = None,
    ):
        self.decoder = codecs.getincrementaldecoder("utf-8")("strict")
        self.buffer, self.data = "", []
        self._max_bytes, self._error_cls = max_buffer_bytes, error_cls
        self._too_large, self._incomplete = too_large_reason, incomplete_reason
        self._invalid_field, self._allowed, self._utf8 = invalid_field_reason, allowed_prefixes, utf8_reason

    def _decode(self, raw: bytes, *, final: bool = False) -> str:
        try:
            return self.decoder.decode(raw, final=final)
        except UnicodeError as exc:
            if self._utf8 is not None:
                raise self._error_cls(self._utf8) from exc
            raise

    def feed(self, raw: bytes) -> list[str]:
        self.buffer += self._decode(raw)
        if len(self.buffer) + sum(map(len, self.data)) > self._max_bytes:
            raise self._error_cls(self._too_large)
        events: list[str] = []
        while "\n" in self.buffer:
            line, self.buffer = self.buffer.split("\n", 1)
            line = line.removesuffix("\r")
            if not line:
                if self.data:
                    events.append("\n".join(self.data))
                    self.data.clear()
            elif line.startswith("data:"):
                self.data.append(line[5:].removeprefix(" "))
            elif self._invalid_field and not line.startswith(self._allowed):
                raise self._error_cls(self._invalid_field)
        return events

    def finish(self) -> None:
        self.buffer += self._decode(b"", final=True)
        if self.buffer or self.data:
            raise self._error_cls(self._incomplete)


def safe_emitter(emit):
    def emit_safely(*args):
        try:
            emit(*args)
        except EvidenceError:
            raise
        except Exception as exc:
            raise EvidenceError("event_sink_failed") from exc

    return emit_safely


def usage_payload(prompt_tokens, completion_tokens) -> dict:
    return {
        "prompt_tokens": prompt_tokens, "completion_tokens": completion_tokens,
        "source": "endpoint.usage", "scope": "completion_tokens",
    }


def verify_numeric_params(observed_params: dict, requested_generation: dict, keys: tuple[str, ...], *, error_reason: str) -> dict:
    effective = {}
    for key in keys:
        req, obs = requested_generation[key], observed_params.get(key)
        if type(obs) not in (int, float) or not math.isclose(req, obs, rel_tol=1e-6, abs_tol=1e-6):
            raise PreflightError(error_reason)
        effective[key] = obs
    return effective


@dataclass
class ResponseState:
    t_send_ns: int
    t_first_content_ns: int | None = None
    t_first_answer_ns: int | None = None
    finish_reason: str | None = None
    completion_tokens: int | None = None
    prompt_tokens: int | None = None
    content: list[str] = field(default_factory=list)
    reasoning: list[str] = field(default_factory=list)
    done: bool = False
    redacted: bool = False

    def terminal(self, now: int, error: str | None = None, state: str | None = None) -> dict:
        success = self.done and self.finish_reason in ("stop", "length") and error is None
        return {
            "execution_state": state or ("completed" if success else "failed"),
            "raw_finish_reason": self.finish_reason,
            "budget_exhausted": self.finish_reason == "length",
            "error_category": error if not success else None, "protocol_complete": self.done,
            "t_send_ns": self.t_send_ns, "t_first_content_ns": self.t_first_content_ns,
            "t_first_answer_ns": self.t_first_answer_ns, "t_terminal_ns": now,
            "content": "".join(self.content), "reasoning": "".join(self.reasoning),
            "completion_tokens": self.completion_tokens,
            "token_source": "endpoint.usage" if self.completion_tokens is not None else None,
            "token_scope": "completion_tokens" if self.completion_tokens is not None else None,
        }
