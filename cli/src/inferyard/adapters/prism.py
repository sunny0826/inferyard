"""PrismML b10743-adfffbe41 HTTP/SSE contract, verified with local protocol fixtures."""

from __future__ import annotations

import asyncio
import json
import time
from pathlib import Path
from typing import TYPE_CHECKING, final

import httpx

if TYPE_CHECKING:
    from collections.abc import Callable

    from inferyard.contracts.json_digest import JSONRecord, JSONRows, JSONValue

from inferyard.adapters.http_stream import (
    GENERATION_NUMERIC_KEYS, ResponseState, SSEDecoder as _BaseSSEDecoder, loopback_client,
    read_bounded_bytes, safe_emitter, usage_payload, verify_numeric_params,
)
from inferyard.contracts.engine_profiles import (
    disabled_startup, PRISM_BUILD, PRISM_TEMPLATE_PROFILE, matches_prism_build, matches_template,
)
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.json_digest import is_nonneg_int
from inferyard.contracts.redaction import Redactor
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError, PreflightError

BUILD = PRISM_BUILD
MAX_RESPONSE_BYTES = 8 * 1024**2


def _template_binding(model):
    try:
        return {"profile": PRISM_TEMPLATE_PROFILE, "source": Path(model["template_path"]).read_bytes().decode("utf-8")}
    except (OSError, UnicodeError) as exc:
        raise PreflightError("service_template_mismatch") from exc


class ProtocolError(RuntimeError):
    pass


class SSEDecoder(_BaseSSEDecoder):
    def __init__(self):
        super().__init__(error_cls=ProtocolError)


class StreamProtocol:
    def __init__(self, state: ResponseState, redactor: Redactor, emit, *, arrivals=False, streaming=True):
        self.state, self.emit, self.arrivals, self.arrival_index = state, safe_emitter(emit), arrivals, 0
        self.streams = {"content": redactor.stream(), "reasoning": redactor.stream()}
        if arrivals:
            self.emit("arrival_capture", {"streaming": streaming, "source": "decoded_delta"}, state.t_send_ns)

    def _text(self, channel, text, timestamp):
        if not isinstance(text, str):
            raise ProtocolError("invalid_content_type")
        if text:
            if self.arrivals:
                self.arrival_index += 1
                self.emit("block_arrived", {"index": self.arrival_index, "channel": channel}, timestamp)
            if self.state.t_first_content_ns is None:
                self.state.t_first_content_ns = timestamp
            if channel == "content" and self.state.t_first_answer_ns is None:
                self.state.t_first_answer_ns = timestamp
        safe = self.streams[channel].feed(text)
        getattr(self.state, channel).append(safe)
        self.emit(channel, {"text": safe}, timestamp)

    def flush(self, timestamp):
        for channel, redactor in self.streams.items():
            if safe := redactor.feed("", final=True):
                getattr(self.state, channel).append(safe)
                self.emit(channel, {"text": safe}, timestamp)
            self.state.redacted |= redactor.changed

    def accept(self, data: str, timestamp: int):
        if self.state.done:
            raise ProtocolError("event_after_done")
        if data == "[DONE]":
            if self.state.finish_reason not in ("stop", "length"):
                raise ProtocolError("missing_or_unexpected_finish_reason")
            self.flush(timestamp)
            self.state.done = True
            self.emit("protocol_end", {}, timestamp)
            return
        try:
            event = strict_json_loads(data)
        except ContractError as exc:
            raise ProtocolError("invalid_sse_json") from exc
        if not isinstance(event, dict) or event.get("error"):
            raise ProtocolError("service_error_event")
        if self.arrivals and "timings" in event:
            choices = event.get("choices", [])
            final = self.state.finish_reason is not None or (
                isinstance(choices, list)
                and any(isinstance(c, dict) and c.get("finish_reason") in ("stop", "length") for c in choices)
            )
            self.emit("engine_timings", capture_timings(event["timings"], final=final), timestamp)
        if (usage := event.get("usage")) is not None:
            if not isinstance(usage, dict):
                raise ProtocolError("invalid_usage")
            for key in ("completion_tokens", "prompt_tokens"):
                val = usage.get(key)
                if val is not None and not is_nonneg_int(val):
                    raise ProtocolError("invalid_usage")
                setattr(self.state, key, val)
            self.emit("usage", usage_payload(self.state.prompt_tokens, self.state.completion_tokens), timestamp)
        choices = event.get("choices")
        if not isinstance(choices, list) or len(choices) > 1:
            raise ProtocolError("invalid_choices")
        if not choices:
            return
        choice = choices[0]
        if not isinstance(choice, dict) or type(choice.get("index")) is not int or choice["index"] != 0:
            raise ProtocolError("invalid_choice")
        delta = choice.get("delta", {})
        if not isinstance(delta, dict):
            raise ProtocolError("invalid_delta")
        for field_name, channel in (("content", "content"), ("reasoning_content", "reasoning"), ("reasoning", "reasoning")):
            if delta.get(field_name) is not None:
                if self.state.finish_reason is not None and delta[field_name] != "":
                    raise ProtocolError("content_after_finish")
                self._text(channel, delta[field_name], timestamp)
        if (reason := choice.get("finish_reason")) is not None:
            if not isinstance(reason, str) or self.state.finish_reason is not None:
                raise ProtocolError("invalid_finish_reason")
            self.state.finish_reason = reason
            self.emit("finish", {"raw_finish_reason": reason}, timestamp)
            if reason not in ("stop", "length"):
                raise ProtocolError("unexpected_finish_reason")


def request_body(config: dict, prompt: str, *, stream=True) -> dict:
    gen = dict(config["generation"])
    gen.pop("seed_support")
    reasoning = gen.pop("reasoning_mode")
    return {
        "model": config["model"]["display_name"],
        "messages": [{"role": "user", "content": prompt}],
        **gen,
        "n": 1,
        "stream": stream,
        "cache_prompt": config["conditions"]["cache_policy"] == "enabled",
        "chat_template_kwargs": {"enable_thinking": reasoning == "on"},
        **({"stream_options": {"include_usage": True}} if stream else {}),
    }


def check_gpu_offload(backend: str, gpu_layers: str | None) -> None:
    """GPU backends must request offload (positive count, auto or all); CPU must pin -ngl 0."""
    if backend in ("cuda", "metal"):
        if gpu_layers in ("auto", "all"):
            return
        try:
            if int(gpu_layers) <= 0:
                raise ValueError
        except (TypeError, ValueError) as exc:
            raise PreflightError(f"{backend}_offload_not_requested") from exc
    elif gpu_layers != "0":
        raise PreflightError("required_startup_option_unverified")


def _cli_option(args, *names):
    val, i = None, 0
    while i < len(args):
        arg = args[i]
        if arg in names:
            val, i = (args[i + 1] if i + 1 < len(args) else None), i + 2
            continue
        if any(arg.startswith(n + "=") for n in names):
            val = arg.split("=", 1)[1]
        i += 1
    return val


def _verify_startup_options(config: JSONRecord, args: list[str], cache_protocol: str | None) -> None:
    check_gpu_offload(config["engine"]["backend"], _cli_option(args, "-ngl", "--gpu-layers", "--n-gpu-layers"))
    for actual, expected in (
        (_cli_option(args, "-t", "--threads"), str(config["conditions"]["threads"])),
        (_cli_option(args, "-tb", "--threads-batch"), str(config["conditions"]["threads_batch"])),
        (_cli_option(args, "--reasoning"), config["generation"]["reasoning_mode"]),
    ):
        if actual != expected:
            raise PreflightError("required_startup_option_unverified")
    cache_ok = config["conditions"]["cache_policy"] == "disabled" or (
        config["conditions"]["cache_policy"] == "enabled"
        and cache_protocol == "prism_prefix_reuse.v1"
    )
    if not cache_ok or not disabled_startup(args):
        raise PreflightError("cache_policy_unverified")


async def _consume_sse_stream(
    response: httpx.Response, protocol: StreamProtocol, state: ResponseState,
) -> int:
    decoder = SSEDecoder()
    terminal_time: int | None = None
    async for raw in response.aiter_bytes():
        now = time.monotonic_ns()
        for event in decoder.feed(raw):
            protocol.accept(event, now)
            if state.done:
                terminal_time = now
        if state.done:
            break
    if not state.done or terminal_time is None:
        decoder.finish()
        raise ProtocolError("missing_protocol_end")
    return terminal_time


async def _consume_ordinary_response(response: httpx.Response, protocol: StreamProtocol) -> int:
    raw_body = await read_bounded_bytes(
        response, MAX_RESPONSE_BYTES,
        too_large_error=ProtocolError("response_too_large"),
    )
    ev = strict_json_loads(raw_body.decode("utf-8"))
    choices = ev.get("choices") if isinstance(ev, dict) else None
    if not isinstance(choices, list) or len(choices) != 1:
        raise ProtocolError("invalid_ordinary_response")
    if not isinstance((choice := choices[0]), dict):
        raise ProtocolError("invalid_ordinary_choice")
    if not isinstance((msg := choice.get("message")), dict) or not isinstance(msg.get("content"), str):
        raise ProtocolError("invalid_ordinary_message")
    now = time.monotonic_ns()
    synthetic = {
        "choices": [{"index": 0, "delta": msg, "finish_reason": choice.get("finish_reason")}],
        "usage": ev.get("usage"),
        **({"timings": ev["timings"]} if "timings" in ev else {}),
    }
    protocol.accept(json.dumps(synthetic), now)
    protocol.accept("[DONE]", now)
    return now


class PrismTransportBase:
    build_info = BUILD
    idle_source = "/slots:is_processing"
    request_body = staticmethod(request_body)

    def __init__(
        self,
        origin: str,
        *,
        secret: str | None = None,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self.origin, self.client = loopback_client(origin, secret=secret, transport=transport)
        self.redactor = Redactor([secret] if secret else [])
        self.last_state = None
        self.capture_arrivals = False
        self.cache_protocol: str | None = None

    async def close(self) -> None:
        await self.client.aclose()

    async def management(
        self, path: str, body: JSONRecord | None = None, *, timeout: float = 5,
    ) -> JSONValue:
        try:
            async with asyncio.timeout(timeout):
                resp = await self.client.request("GET" if body is None else "POST", path, json=body if body is not None else None)
                if resp.status_code != 200:
                    raise PreflightError("management_http_error")
                return strict_json_loads(resp.text)
        except (httpx.HTTPError, TimeoutError, ContractError) as exc:
            raise PreflightError("management_unavailable") from exc

    async def token_budget(self, config: JSONRecord, prompt: str) -> JSONRecord:
        from inferyard.runtime.length_prepare import count_template

        record = await count_template(self, config, prompt)
        if record["input_tokens"] + config["generation"]["max_tokens"] > config["conditions"]["context_size"]:
            raise PreflightError("context_budget_exceeded")
        return record

    async def verify_properties(self, config: JSONRecord) -> JSONRecord:
        props = await self.management("/props")
        valid_build = isinstance(props, dict) and (
            props.get("build_info") == self.build_info
            if self.build_info != BUILD
            else matches_prism_build(config["engine"]["release"], props.get("build_info"))
        )
        if not valid_build:
            raise PreflightError("unsupported_engine_build")
        self._verified_build_info = props["build_info"]
        if (
            props.get("total_slots") != getattr(self, "expected_slots", 1)
            or props.get("default_generation_settings", {}).get("n_ctx") != config["conditions"]["context_size"]
            or props.get("model_path") != config["model"]["local_path"]
        ):
            raise PreflightError("service_properties_mismatch")
        binding = _template_binding(config["model"]) if self.build_info == BUILD else None
        if not matches_template(config["model"], props, binding):
            raise PreflightError("service_template_mismatch")
        _verify_startup_options(config, config["engine"]["startup_args"], getattr(self, "cache_protocol", None))
        self.template_identity = binding
        return props


class _PrismServerAdapter(PrismTransportBase):
    async def slots(self) -> JSONRows:
        slots = await self.management("/slots")
        if not isinstance(slots, list) or len(slots) != 1 or not isinstance(slot := slots[0], dict):
            raise PreflightError("unverified_slot_schema")
        if type(slot.get("is_processing")) is not bool or slot.get("id") != 0:
            raise PreflightError("unverified_slot_schema")
        return [slot]

    async def wait_idle(
        self,
        seconds: float = 5,
        observe: Callable[[str, JSONRows | None], None] | None = None,
    ) -> bool:
        deadline = asyncio.get_running_loop().time() + seconds
        backoff, attempt = (0.01, 0.02, 0.05, 0.1, 0.25), 0
        while (remaining := deadline - asyncio.get_running_loop().time()) > 0:
            try:
                async with asyncio.timeout(remaining):
                    slots = await self.slots()
                idle = slots[0]["is_processing"] is False
                if observe:
                    observe("idle" if idle else "busy", slots)
                if idle:
                    return True
            except PreflightError, TimeoutError:
                if observe:
                    observe("unknown", None)
            delay = backoff[min(attempt, len(backoff) - 1)]
            attempt += 1
            await asyncio.sleep(min(delay, max(0, deadline - asyncio.get_running_loop().time())))
        return False

    async def verify_effective(
        self, config: JSONRecord, expected_input_tokens: int, state: ResponseState,
    ) -> JSONRecord:
        slots = await self.slots()
        observed = verify_numeric_params(
            slots[0].get("params", {}), config["generation"], (*GENERATION_NUMERIC_KEYS, "max_tokens"),
            error_reason="generation_parameter_unverified",
        )
        if state.prompt_tokens != expected_input_tokens:
            raise PreflightError("template_token_count_mismatch")
        if config["generation"]["seed_support"] != "supported":
            raise PreflightError("seed_support_not_frozen")
        return {
            "parameters": {
                k: {"requested": config["generation"][k], "effective": v, "verification": "verified", "source": "slots.params"}
                for k, v in observed.items()
            },
            "slots": slots,
            "template_count_matches_usage": True,
            "stop": {"value": config["generation"]["stop"], "source": getattr(self, "_verified_build_info", self.build_info) + ":request_mapping"},
            "reasoning": {"value": config["generation"]["reasoning_mode"], "source": "startup+template"},
            "cache": (
                {"value": config["conditions"]["cache_policy"], "source": "frozen_prefix_reuse_request_policy_not_hit_evidence"}
                if getattr(self, "cache_protocol", None) == "prism_prefix_reuse.v1"
                else {"value": "disabled", "source": "startup+cache_prompt=false"}
            ),
        }

    async def _send_chat_completion(
        self,
        body: JSONRecord,
        emit: Callable[[str, JSONRecord, int], None],
        protocol: StreamProtocol,
        state: ResponseState,
    ) -> int:
        async with self.client.stream("POST", "/v1/chat/completions", json=body) as response:
            if self.capture_arrivals:
                emit("http_response", {"status_code": response.status_code}, time.monotonic_ns())
            if response.status_code != 200:
                raise ProtocolError("http_error")
            if body["stream"]:
                return await _consume_sse_stream(response, protocol, state)
            return await _consume_ordinary_response(response, protocol)

    async def generate(
        self,
        body: JSONRecord,
        timeout: float,
        emit: Callable[[str, JSONRecord, int], None] = lambda *args: None,
        *,
        before_send: Callable[[int], bool] | None = None,
    ) -> JSONRecord | None:
        self.last_state = None
        send_ns = time.monotonic_ns()
        if before_send is not None and not before_send(send_ns):
            return None
        state = self.last_state = ResponseState(send_ns)
        protocol = StreamProtocol(state, self.redactor, emit, arrivals=self.capture_arrivals, streaming=body["stream"])
        error = terminal_time = None
        try:
            async with asyncio.timeout(timeout):
                terminal_time = await self._send_chat_completion(body, emit, protocol, state)
        except TimeoutError:
            error = "total_timeout"
        except httpx.HTTPError:
            error = "transport_error"
        except ProtocolError as exc:
            error = str(exc)
        except ContractError, UnicodeError, ValueError, KeyError, TypeError:
            error = "protocol_error"
        except asyncio.CancelledError:
            protocol.flush(time.monotonic_ns())
            raise
        now = terminal_time if terminal_time is not None and error is None else time.monotonic_ns()
        protocol.flush(now)
        return state.terminal(now, error)


@final
class PrismAdapter(_PrismServerAdapter):
    """Verified llama-server adapter for Prism builds."""


LLAMA_CPP_BUILD = "b11146-7fe450e19"
LLAMA_CPP_COMPONENT = "llama_cpp_b11146_v1"


@final
class LlamaCppAdapter(_PrismServerAdapter):
    build_info = LLAMA_CPP_BUILD

    async def verify_properties(self, config: JSONRecord) -> JSONRecord:
        if config["engine"]["adapter"] != LLAMA_CPP_COMPONENT or config["engine"]["release"] != LLAMA_CPP_BUILD:
            raise PreflightError("unsupported_engine_release")
        if config["engine"]["backend"] != "cpu":
            raise PreflightError("unsupported_engine_backend")
        if config["engine"].get("slots_debug") is not True:
            raise PreflightError("upstream_slots_debug_not_frozen")
        if getattr(self, "cache_protocol", None) is not None:
            raise PreflightError("upstream_cache_protocol_not_implemented")
        props = await super().verify_properties(config)
        if props.get("endpoint_slots") is not True:
            raise PreflightError("upstream_slots_endpoint_unverified")
        return props

    async def verify_effective(
        self, config: JSONRecord, expected_input_tokens: int, state: ResponseState
    ) -> JSONRecord:
        result = await super().verify_effective(config, expected_input_tokens, state)
        params = result["slots"][0].get("params", {})
        if params.get("n_predict") != config["generation"]["max_tokens"]:
            raise PreflightError("generation_parameter_unverified")
        if params.get("stop") != config["generation"]["stop"]:
            raise PreflightError("stop_parameter_unverified")
        result["stop"] = {"value": config["generation"]["stop"], "source": "slots.params.stop"}
        return result
