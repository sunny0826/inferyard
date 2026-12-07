"""Pinned upstream transport for separately versioned concurrency/tool experiments."""

from __future__ import annotations

import asyncio
import time
from typing import TYPE_CHECKING

import httpx

from inferyard.adapters.http_stream import GENERATION_NUMERIC_KEYS, verify_numeric_params
from inferyard.adapters.prism import (
    LLAMA_CPP_BUILD as BUILD, PrismTransportBase, SSEDecoder, request_body,
)
from inferyard.analysis.scoring import score_case
from inferyard.contracts.json_digest import is_nonneg_int
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import EvidenceError, PreflightError
from inferyard.extensions.native_tool_stream import ToolStream
from inferyard.extensions.native_tools import parse_reply

if TYPE_CHECKING:
    from collections.abc import Callable

    from inferyard.contracts.json_digest import JSONRecord, JSONRows


def _verify_extension_config(cfg: JSONRecord) -> None:
    if cfg["engine"]["adapter"] != "llama_cpp_b11146_v1" or cfg["engine"]["release"] != BUILD or not cfg["engine"].get("slots_debug"):
        raise PreflightError("extension_requires_pinned_upstream_debug_slots")
    if cfg["conditions"]["cache_policy"] != "disabled":
        raise PreflightError("extension_cache_protocol_not_qualified")
    if any(a.split("=", 1)[0] in ("--agent", "--tools", "--tools-runtime", "--mcp-server") for a in cfg["engine"]["startup_args"]):
        raise PreflightError("extension_server_side_tools_not_allowed")


class ExtensionTransport(PrismTransportBase):
    build_info = BUILD

    def __init__(
        self,
        config: JSONRecord,
        cases: JSONRows,
        *,
        answer_policy: JSONRecord | None = None,
        secret: str | None = None,
        concurrency: int = 1,
        emit: Callable[[str, JSONRecord], None] | None = None,
    ) -> None:
        super().__init__(config["endpoint"]["url"], secret=secret)
        self.config, self.cases = config, {c["case_id"]: c for c in cases}
        self.concurrency = self.expected_slots = concurrency
        self.record = emit or (lambda *args: None)
        self.answer_policy = answer_policy or {"strip_line_edges": True, "ignore_empty_lines": True}

    async def slots(self) -> JSONRows:
        rows = await self.management("/slots")
        if not isinstance(rows, list) or len(rows) != self.concurrency:
            raise PreflightError("extension_slot_identity_unverified")
        verified: JSONRows = []
        for row in rows:
            if not isinstance(row, dict) or type(row.get("id")) is not int or type(row.get("is_processing")) is not bool:
                raise PreflightError("extension_slot_identity_unverified")
            verified.append(row)
        ordered = sorted(verified, key=lambda r: int(r["id"]))
        if [r["id"] for r in ordered] != list(range(self.concurrency)):
            raise PreflightError("extension_slot_identity_unverified")
        return ordered

    async def verify(self, *, tools: bool = False) -> JSONRecord:
        cfg = self.config
        _verify_extension_config(cfg)
        props = await super().verify_properties(cfg)
        if props.get("build_info") != BUILD or props.get("total_slots") != self.concurrency or props.get("endpoint_slots") is not True:
            raise PreflightError("extension_properties_unverified")
        if tools and props.get("chat_template_caps", {}).get("supports_tool_calls") is not True:
            raise PreflightError("extension_native_tools_capability_unverified")
        tmpl = await self.management("/apply-template", {"messages": [{"role": "user", "content": "模板核验"}]})
        if not isinstance(tmpl.get("prompt"), str):
            raise PreflightError("extension_template_unavailable")
        slots = await self.slots()
        if any(r["is_processing"] for r in slots):
            raise PreflightError("extension_slots_busy")
        self.record("capability", {"props": props, "slots": slots})
        return props

    async def wait_idle(self, slot: int, timeout: float) -> bool:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if not (await self.slots())[slot]["is_processing"]:
                return True
            await asyncio.sleep(0.05)
        return False

    async def probe_cancellation(self) -> None:
        first = next(iter(self.cases.values()))
        body = {**request_body(self.config, first["prompt"], stream=True), "id_slot": 0}

        async def hold() -> None:
            async with self.client.stream("POST", "/v1/chat/completions", json=body) as resp:
                if resp.status_code != 200:
                    raise EvidenceError("extension_cancel_probe_http_error")
                await asyncio.sleep(3)

        task, busy = asyncio.create_task(hold()), False
        try:
            async with asyncio.timeout(3):
                while not task.done():
                    if (await self.slots())[0]["is_processing"]:
                        busy = True
                        break
                    await asyncio.sleep(0.01)
        finally:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)
        idle = await self.wait_idle(0, 5)
        self.record("cancellation_probe", {"slot_id": 0, "busy_observed": busy, "idle_after_cancel": idle})
        if not busy or not idle:
            raise PreflightError("extension_cancellation_capability_unverified")

    async def _stream_completion(self, body: JSONRecord) -> JSONRecord:
        decoder, protocol = SSEDecoder(), ToolStream()
        async with self.client.stream("POST", "/v1/chat/completions", json=body) as resp:
            if resp.status_code != 200:
                raise EvidenceError("extension_completion_http_error")
            async for raw in resp.aiter_bytes():
                for data in decoder.feed(raw):
                    protocol.feed(data)
            decoder.finish()
        return protocol.finish()

    async def completion(
        self,
        messages: JSONRows,
        *,
        slot: int = 0,
        tools: JSONRows | None = None,
        stream: bool = False,
    ) -> JSONRecord:
        body = {**request_body(self.config, "", stream=stream), "messages": messages, "id_slot": slot}
        if tools:
            body.update(tools=tools, tool_choice="auto", parallel_tool_calls=False, parse_tool_calls=True)
        try:
            async with asyncio.timeout(self.config["execution"]["timeout_seconds"]):
                expected = await self.tool_input_tokens(body) if tools else None
                if stream:
                    reply = await self._stream_completion(body)
                else:
                    resp = await self.client.post("/v1/chat/completions", json=body)
                    if resp.status_code != 200 or len(resp.content) > 1024 * 1024:
                        raise EvidenceError("extension_completion_http_or_size_error")
                    reply = strict_json_loads(resp.text)
                if tools:
                    await self.verify_tool_parameters(expected, reply, slot)
                return reply
        except httpx.HTTPError as exc:
            raise EvidenceError("extension_transport_failure") from exc

    async def infer(self, case_id: str, slot: int) -> JSONRecord:
        case = self.cases[case_id]
        count = await self.token_budget(self.config, case["prompt"])
        reply = await self.completion([{"role": "user", "content": case["prompt"]}], slot=slot)
        message, reason = parse_reply(reply)
        if reason != "stop":
            raise EvidenceError("extension_answer_finish_invalid")
        usage = reply.get("usage", {})
        if usage.get("prompt_tokens") != count["input_tokens"]:
            raise PreflightError("extension_template_count_mismatch")
        params = await self.verify_slot_parameters(slot)
        answer = message["content"]
        redacted = self.redactor.text(answer)
        quality = None if answer != redacted else score_case(case, answer, self.answer_policy)["quality_state"] == "pass"
        self.record("effective_parameters", {"case_id": case_id, "slot_id": slot, "params": params, "usage": usage})
        return {"state": "completed", "protocol_complete": True, "quality_pass": quality, "answer": redacted, "usage": usage}

    async def tool_input_tokens(self, body: JSONRecord) -> int:
        tmpl = await self.management(
            "/apply-template",
            {"messages": body["messages"], "tools": body["tools"], "add_generation_prompt": True, "chat_template_kwargs": body["chat_template_kwargs"]},
        )
        if not isinstance(tmpl.get("prompt"), str):
            raise PreflightError("extension_tool_template_unverified")
        ids = (await self.management("/tokenize", {"content": tmpl["prompt"], "add_special": True, "parse_special": True})).get("tokens")
        if not isinstance(ids, list) or any(not is_nonneg_int(t) for t in ids):
            raise PreflightError("extension_tool_tokens_unverified")
        if len(ids) + self.config["generation"]["max_tokens"] > self.config["conditions"]["context_size"]:
            raise PreflightError("extension_tool_context_budget_exceeded")
        return len(ids)

    async def verify_tool_parameters(self, expected_tokens: int | None, reply: JSONRecord, slot: int) -> None:
        if reply.get("usage", {}).get("prompt_tokens") != expected_tokens:
            raise PreflightError("extension_tool_template_count_mismatch")
        params = await self.verify_slot_parameters(slot)
        self.record("tool_effective_parameters", {"slot_id": slot, "params": params, "usage": reply.get("usage"), "input_tokens": expected_tokens})

    async def verify_slot_parameters(self, slot: int) -> JSONRecord:
        params = (await self.slots())[slot].get("params", {})
        verify_numeric_params(params, self.config["generation"], GENERATION_NUMERIC_KEYS, error_reason="extension_effective_parameter_unverified")
        if params.get("n_predict") != self.config["generation"]["max_tokens"] or params.get("stop") != self.config["generation"]["stop"]:
            raise PreflightError("extension_output_parameters_unverified")
        return params
