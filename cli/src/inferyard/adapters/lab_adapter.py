"""Formal serial text adapter with discovered lab or native observation capabilities."""

import asyncio
import codecs
import time
import uuid

import httpx

from inferyard.adapters.http_stream import (
    ResponseState, loopback_client, read_bounded_bytes, safe_emitter, usage_payload,
)
from inferyard.adapters.lab_generation import GenerationDecoder
from inferyard.adapters.lab_parameters import LabParameters
from inferyard.adapters.native_observation import NativeObservation, OpenAIGenerationDecoder
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.lab_observation import (
    ObservationTracker, is_idle, parse_cancel, parse_identity, parse_lifecycle, parse_request,
)
from inferyard.contracts.lab_observation_json import (
    MAX_GENERATION_WIRE_BYTES, MAX_RESPONSE_BYTES, LabProtocolError, load_strict,
)
from inferyard.contracts.redaction import Redactor
from inferyard.errors import PreflightError

_LAB_USAGE_KEYS = ("prompt_tokens", "completion_tokens", "cached_tokens", "reasoning_tokens", "usage_missing_reasons")


class LabAdapter(LabParameters, NativeObservation):
    halt_on_failed = True
    idle_source = "/lab/v1/lifecycle"
    engine_id = None
    timing_definition = None

    def __init__(self, origin, *, secret=None, transport=None):
        self.origin, self.client = loopback_client(origin, secret=secret, transport=transport, use_ssl_context=True)
        self.redactor = Redactor([secret] if secret else [])
        self.binding = self.tracker = self.last_state = self.pending_request = None
        self.capture_arrivals = self.native_uncertain = False
        self.drain_seconds, self.observations = 5, []
        self.capability_evidence = self.next_request_id = None

    async def close(self):
        await self.client.aclose()

    async def read(self, path, body=None, *, deadline, headers=None):
        try:
            async with asyncio.timeout_at(deadline):
                async with self.client.stream("GET" if body is None else "POST", path, json=body, headers=headers) as resp:
                    if resp.status_code != 200:
                        raise PreflightError("lab_contract_http_error")
                    return await read_bounded_bytes(
                        resp, MAX_RESPONSE_BYTES, too_large_error=PreflightError("lab_contract_response_too_large"), deadline=deadline,
                    )
        except (httpx.HTTPError, TimeoutError) as exc:
            raise PreflightError("lab_contract_unavailable") from exc

    async def identity(self, *, deadline):
        raw = await self.read("/lab/v1/identity", deadline=deadline)
        try:
            value = parse_identity(raw, expected_engine=self.engine_id)
        except LabProtocolError as exc:
            raise PreflightError(str(exc)) from exc
        if self.binding is not None and value != self.binding:
            raise PreflightError("lab_identity_changed")
        if self.binding is None:
            if not all(value["capabilities"].values()):
                raise PreflightError("lab_required_capability_missing")
            self.binding, self.tracker = value, ObservationTracker(value["server_instance_id"])
        if time.monotonic() >= deadline:
            raise PreflightError("lab_contract_deadline_exceeded")
        return value

    def headers(self, request_id=None):
        if self.observation_mode == "native":
            return {}
        return {"X-Lab-Instance-ID": self.binding["server_instance_id"], **({"X-Lab-Request-ID": request_id} if request_id is not None else {})}

    async def lifecycle(self, *, deadline):
        raw = await self.read("/lab/v1/lifecycle", deadline=deadline, headers=self.headers())
        try:
            value = parse_lifecycle(raw, expected_instance_id=self.binding["server_instance_id"])
            self.tracker.accept_lifecycle(value)
        except LabProtocolError as exc:
            raise PreflightError(str(exc)) from exc
        return value

    async def request_status(self, request_id, *, deadline):
        raw = await self.read(f"/lab/v1/requests/{request_id}", deadline=deadline, headers=self.headers())
        try:
            value = parse_request(raw, expected_instance_id=self.binding["server_instance_id"], expected_request_id=request_id)
            self.tracker.accept_request(value)
        except LabProtocolError as exc:
            raise PreflightError(str(exc)) from exc
        return value

    async def management(self, path, body=None, *, timeout=5):
        return load_strict(await self.read(path, body, deadline=time.monotonic() + timeout, headers=self.headers()), "lab_invalid_management")

    @staticmethod
    def request_body(config, prompt, *, stream=True):
        gen = {k: v for k, v in config["generation"].items() if k not in ("seed_support", "reasoning_mode")}
        return {
            "model": config["model"]["display_name"],
            "messages": [{"role": "user", "content": prompt}],
            **gen,
            "n": 1,
            "stream": stream,
            **({"stream_options": {"include_usage": True}} if stream else {}),
        }

    def prepare_request(self, body):
        if self.observation_mode == "native":
            self.next_request_id = uuid.uuid4().hex
            return dict(body)
        if self.binding is None:
            raise PreflightError("lab_identity_not_bound")
        return {**body, "lab_request_id": uuid.uuid4().hex, "lab_server_instance_id": self.binding["server_instance_id"]}

    async def wait_idle(self, seconds=5, observe=None):
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            await self.identity(deadline=deadline)
            req = await self.request_status(self.pending_request, deadline=deadline) if self.pending_request is not None else None
            snapshot = await self.lifecycle(deadline=deadline)
            await self.identity(deadline=deadline)
            idle = is_idle(snapshot) and (req is None or req["phase"] == "released")
            if observe:
                observe("idle" if idle else "busy", {"lifecycle": snapshot, "request": req, "cancellation": self.observations[-1] if self.observations else None})
            if idle:
                self.pending_request = None
                self.observations.clear()
                return True
            await asyncio.sleep(min(0.02, max(0, deadline - time.monotonic())))
        return False

    async def cancel(self, request_id):
        if self.observation_mode == "native":
            self.native_uncertain = True
            self.native_cancellation = {
                "client_action": "close_http_response_context",
                "native_cancel": None,
                "missing_reason": "request_cancel_endpoint_not_discovered",
            }
            return self.native_cancellation
        raw = await self.read(f"/lab/v1/requests/{request_id}/cancel", {}, deadline=time.monotonic() + self.drain_seconds, headers=self.headers())
        try:
            value = parse_cancel(raw, expected_instance_id=self.binding["server_instance_id"], expected_request_id=request_id)
        except LabProtocolError as exc:
            raise PreflightError(str(exc)) from exc
        if "error" in value:
            raise PreflightError("lab_cancel_unconfirmed")
        self.observations.append(value)
        return value

    async def generate(self, body, timeout, emit=lambda *args: None, *, before_send=None):
        self.last_state = None
        native = self.observation_mode == "native"
        if self.binding is None and not native:
            raise PreflightError("lab_identity_not_bound")
        if not native and "lab_request_id" not in body:
            body = self.prepare_request(body)
        request_id = (self.next_request_id or uuid.uuid4().hex) if native else body["lab_request_id"]
        self.next_request_id = None
        instance_id = "0" * 32 if native else self.binding["server_instance_id"]
        if not native and body.get("lab_server_instance_id") != instance_id:
            raise PreflightError("lab_instance_mismatch")
        send_ns = time.monotonic_ns()
        decoder = (OpenAIGenerationDecoder if native else GenerationDecoder)(request_id, instance_id, streaming=body["stream"], t_send_ns=send_ns)
        if before_send is not None and not before_send(send_ns):
            return None
        state = self.last_state = ResponseState(send_ns)
        state.request_id = self.pending_request = request_id
        if native:
            self.native_uncertain = True
        text_streams = {k: self.redactor.stream() for k in ("content", "reasoning")}
        lengths = dict.fromkeys(text_streams, 0)
        wire_utf8, wire_redactor = codecs.getincrementaldecoder("utf-8")("strict"), self.redactor.stream()
        arrival_index, wire_bytes, previous_usage = 0, 0, None
        safe_emit = safe_emitter(emit)

        def sync(now, *, final=False):
            nonlocal arrival_index, previous_usage
            val = decoder.snapshot()
            for attr in ("prompt_tokens", "completion_tokens", "t_first_content_ns", "t_first_answer_ns"):
                setattr(state, attr, val[attr])
            for key, stream in text_streams.items():
                delta = val[key][lengths[key] :]
                lengths[key] = len(val[key])
                if delta.strip() and self.capture_arrivals:
                    arrival_index += 1
                    safe_emit("block_arrived", {"index": arrival_index, "channel": key}, now)
                if safe := stream.feed(delta, final=final):
                    getattr(state, key).append(safe)
                    safe_emit(key, {"text": safe}, now)
                state.redacted |= stream.changed
            if state.finish_reason is None and val["finish_reason"] is not None:
                state.finish_reason = val["finish_reason"]
                safe_emit("finish", {"raw_finish_reason": state.finish_reason}, now)
            usage = (state.prompt_tokens, state.completion_tokens)
            if usage != previous_usage and any(v is not None for v in usage):
                safe_emit("usage", usage_payload(*usage), now)
                previous_usage = usage

        def wire(raw, now, *, final=False):
            if text := wire_redactor.feed(wire_utf8.decode(raw, final=final), final=final):
                payload = (
                    {"client_request_id": request_id, "text": text} if native
                    else {"request_id": request_id, "server_instance_id": instance_id, "text": text}
                )
                safe_emit("native_wire" if native else "lab_wire", payload, now)
            state.redacted |= wire_redactor.changed

        error = terminal_ns = None
        try:
            if self.capture_arrivals:
                safe_emit("arrival_capture", {"streaming": body["stream"], "source": "decoded_delta"}, send_ns)
            deadline = time.monotonic() + timeout
            async with asyncio.timeout_at(deadline):
                async with self.client.stream("POST", "/v1/chat/completions", json=body, headers=self.headers(request_id)) as resp:
                    safe_emit("http_response", {"status_code": resp.status_code}, time.monotonic_ns())
                    if resp.status_code != 200:
                        raise LabProtocolError("http_error")
                    async for raw in resp.aiter_bytes():
                        now = time.monotonic_ns()
                        wire_bytes += len(raw)
                        if wire_bytes > MAX_GENERATION_WIRE_BYTES:
                            raise LabProtocolError("lab_generation_size")
                        wire(raw, now)
                        try:
                            decoder.feed(raw, observed_ns=now)
                        finally:
                            sync(now)
                        if time.monotonic() >= deadline:
                            raise TimeoutError
                    now = time.monotonic_ns()
                    try:
                        val = decoder.finish(observed_ns=now)
                    finally:
                        sync(now)
                    wire(b"", now, final=True)
                    sync(now, final=True)
                    timings = getattr(decoder, "timings", None)
                    if self.capture_arrivals and self.timing_definition and timings is not None:
                        safe_emit("engine_timings", capture_timings(timings, final=state.finish_reason is not None, definition=self.timing_definition), now)
                    if time.monotonic() >= deadline:
                        raise TimeoutError
                    state.done = True
                    if native:
                        self.native_uncertain = False
                        self.pending_request = None
                    terminal_ns = now
                    safe_emit("usage", usage_payload(state.prompt_tokens, state.completion_tokens), now)
                    safe_emit("lab_usage", {k: val[k] for k in _LAB_USAGE_KEYS}, now)
                    safe_emit("protocol_end", {}, now)
        except TimeoutError:
            error = "total_timeout"
        except httpx.HTTPError:
            error = "transport_error"
        except LabProtocolError as exc:
            error = str(exc)
        except UnicodeError:
            error = "lab_generation_utf8"
        except BaseException:
            try:
                sync(time.monotonic_ns(), final=True)
            finally:
                try:
                    await self.cancel(request_id)
                except PreflightError:
                    pass
            raise
        if error is not None:
            sync(time.monotonic_ns(), final=True)
            try:
                await self.cancel(request_id)
            except PreflightError:
                error += "_cancel_unconfirmed"
        return state.terminal(terminal_ns if error is None else time.monotonic_ns(), error)


class KVMemAdapter(LabAdapter):
    engine_id = "kvmem"


class NInferAdapter(LabAdapter):
    engine_id = "ninfer"
