"""Property-based tests for batch context/token budgets and SSE wire streaming."""

from __future__ import annotations

import json
from pathlib import Path
from unittest.mock import patch

import pytest
from hypothesis import given, settings, strategies as st

from inferyard.adapters.lab_generation import GenerationDecoder, SIZE_REASON
from inferyard.adapters.native_observation import OpenAIGenerationDecoder
from inferyard.config.local_engines.candidate_batch import (
    DEFAULT_CONTEXT_SIZE,
    MAX_GENERATION_TOKENS,
    bundle_has_svg,
    bundle_target_max_tokens,
    default_batch_context,
    default_bundle_timeout_seconds,
    resolve_bundle_max_tokens,
)
from inferyard.contracts.lab_observation_json import (
    MAX_GENERATION_WIRE_BYTES,
    LabProtocolError,
)

_SETTINGS = settings(max_examples=120, derandomize=True, database=None, deadline=None)
_REQ_ID = "a" * 32
_INST_ID = "b" * 32


@st.composite
def _bundle_spec(draw: st.DrawFn) -> dict:
    has_svg = draw(st.booleans())
    cases = [{"id": "c1", "category": "svg" if has_svg else "general"}]
    if draw(st.booleans()):
        cases.append({"id": "c2", "category": "general"})
    bundle: dict = {"bundle_id": "test-bundle", "cases": cases}
    if draw(st.booleans()):
        hints: dict[str, int] = {}
        if draw(st.booleans()):
            hints["default_max_tokens"] = draw(st.integers(min_value=1, max_value=40000))
        if draw(st.booleans()):
            hints["reasoning_max_tokens"] = draw(st.integers(min_value=1, max_value=40000))
        if hints:
            bundle["execution_hints"] = hints
    return bundle


@_SETTINGS
@given(
    bundles=st.lists(_bundle_spec(), min_size=1, max_size=5),
    resolved_mode=st.sampled_from([None, "off", "on"]),
    model_ctx=st.one_of(st.none(), st.integers(min_value=512, max_value=262144)),
)
def test_batch_context_and_resolved_max_tokens_invariants(
    bundles: list[dict],
    resolved_mode: str | None,
    model_ctx: int | None,
) -> None:
    """Batch default context and per-bundle max_tokens satisfy headroom, cap, and clamp bounds."""
    targets = [(Path(f"/tmp/b{i}.json"), bundle, Path(f"/tmp/out{i}"), None, {}) for i, bundle in enumerate(bundles)]
    with patch(
        "inferyard.config.local_engines.candidate_batch.read_model_context_length",
        return_value=model_ctx,
    ):
        batch_ctx = default_batch_context(targets, resolved_mode, Path("/tmp/model.gguf"))

    assert DEFAULT_CONTEXT_SIZE <= batch_ctx <= MAX_GENERATION_TOKENS
    if model_ctx is not None and model_ctx >= DEFAULT_CONTEXT_SIZE:
        assert batch_ctx <= model_ctx

    max_needed = max(
        min(bundle_target_max_tokens(b, resolved_mode), MAX_GENERATION_TOKENS)
        for b in bundles
    )
    if max_needed <= DEFAULT_CONTEXT_SIZE:
        assert batch_ctx == DEFAULT_CONTEXT_SIZE
    elif model_ctx is not None:
        assert batch_ctx == max(DEFAULT_CONTEXT_SIZE, min(max_needed, model_ctx))
    else:
        assert batch_ctx == max_needed

    for bundle in bundles:
        tokens = resolve_bundle_max_tokens(
            bundle,
            batch_ctx,
            explicit_max_tokens=None,
            resolved_mode=resolved_mode,
        )
        headroom = min(256, batch_ctx // 2)
        assert 1 <= tokens <= min(batch_ctx - headroom, MAX_GENERATION_TOKENS)
        assert tokens <= bundle_target_max_tokens(bundle, resolved_mode)

        timeout = default_bundle_timeout_seconds(bundle, resolved_mode)
        if resolved_mode == "on" and bundle_has_svg(bundle):
            assert timeout == 1200
        else:
            assert timeout == 600


@_SETTINGS
@given(
    bundle=_bundle_spec(),
    context=st.integers(min_value=1, max_value=131072),
    explicit=st.integers(min_value=1, max_value=MAX_GENERATION_TOKENS),
    resolved_mode=st.sampled_from([None, "off", "on"]),
)
def test_explicit_max_tokens_always_wins_verbatim(
    bundle: dict, context: int, explicit: int, resolved_mode: str | None
) -> None:
    assert (
        resolve_bundle_max_tokens(
            bundle, context, explicit_max_tokens=explicit, resolved_mode=resolved_mode
        )
        == explicit
    )


def _build_sse_stream(
    deltas: list[tuple[str, str]],
    finish_reason: str,
    prompt_tokens: int,
    completion_tokens: int,
    sep: bytes,
) -> bytes:
    frames: list[bytes] = []
    for field, text in deltas:
        payload = {
            "lab_request_id": _REQ_ID,
            "lab_server_instance_id": _INST_ID,
            "choices": [{"index": 0, "delta": {field: text}, "finish_reason": None}],
        }
        frames.append(b"data: " + json.dumps(payload, ensure_ascii=False).encode("utf-8") + sep + sep)
    terminal = {
        "lab_request_id": _REQ_ID,
        "lab_server_instance_id": _INST_ID,
        "choices": [{"index": 0, "delta": {}, "finish_reason": finish_reason}],
        "usage": {
            "prompt_tokens": prompt_tokens,
            "completion_tokens": completion_tokens,
        },
    }
    frames.append(b"data: " + json.dumps(terminal, ensure_ascii=False).encode("utf-8") + sep + sep)
    frames.append(b"data: [DONE]" + sep + sep)
    return b"".join(frames)


def _decode_in_chunks(
    wire: bytes, cut_points: list[int], decoder_cls: type[GenerationDecoder]
) -> dict:
    decoder = decoder_cls(_REQ_ID, _INST_ID, streaming=True, t_send_ns=100)
    t_ns = 100
    prev = 0
    for cut in cut_points:
        if prev < cut <= len(wire):
            t_ns += 10
            decoder.feed(wire[prev:cut], observed_ns=t_ns)
            prev = cut
    if prev < len(wire):
        t_ns += 10
        decoder.feed(wire[prev:], observed_ns=t_ns)
    return decoder.finish(observed_ns=t_ns + 10)


@_SETTINGS
@given(
    use_openai=st.booleans(),
    deltas=st.lists(
        st.tuples(
            st.sampled_from(["reasoning", "reasoning_content", "content"]),
            st.text(min_size=1, max_size=32),
        ),
        min_size=1,
        max_size=12,
    ),
    finish_reason=st.sampled_from(["stop", "length"]),
    prompt_tokens=st.integers(min_value=1, max_value=4096),
    completion_tokens=st.integers(min_value=1, max_value=32768),
    sep=st.sampled_from([b"\n", b"\r\n"]),
    cut_ratios=st.lists(st.floats(min_value=0.0, max_value=1.0), min_size=0, max_size=25),
)
def test_generation_decoder_streaming_is_chunk_boundary_invariant(
    use_openai: bool,
    deltas: list[tuple[str, str]],
    finish_reason: str,
    prompt_tokens: int,
    completion_tokens: int,
    sep: bytes,
    cut_ratios: list[float],
) -> None:
    """Splitting an SSE wire stream at arbitrary byte offsets (incl. mid-UTF-8/CRLF) yields identical output."""
    decoder_cls = OpenAIGenerationDecoder if use_openai else GenerationDecoder
    normalized_deltas = [
        ("reasoning" if (not use_openai and field == "reasoning_content") else field, text)
        for field, text in deltas
    ]
    wire = _build_sse_stream(normalized_deltas, finish_reason, prompt_tokens, completion_tokens, sep)
    whole = _decode_in_chunks(wire, [], decoder_cls)
    cuts = sorted({int(r * len(wire)) for r in cut_ratios if 0 < int(r * len(wire)) < len(wire)})
    chunked = _decode_in_chunks(wire, cuts, decoder_cls)

    for key in (
        "content",
        "reasoning",
        "finish_reason",
        "protocol_complete",
        "prompt_tokens",
        "completion_tokens",
        "usage_missing_reasons",
    ):
        assert chunked[key] == whole[key]
    expected_content = "".join(text for field, text in normalized_deltas if field == "content")
    expected_reasoning = "".join(
        text for field, text in normalized_deltas if field in ("reasoning", "reasoning_content")
    )
    assert chunked["content"] == expected_content
    assert chunked["reasoning"] == expected_reasoning


@settings(max_examples=20, derandomize=True, database=None, deadline=None)
@given(
    over_by=st.integers(min_value=1, max_value=4096),
    chunk_size=st.integers(min_value=65536, max_value=1024 * 1024),
)
def test_generation_decoder_wire_limit_is_chunk_size_invariant(
    over_by: int, chunk_size: int
) -> None:
    """Short blank-line-delimited SSE frames succeed up to 16 MiB and fail at 16 MiB + 1 B."""
    # Each 1024 B frame ends with a blank line so _dispatch_frame resets _frame_bytes every frame,
    # isolating the 16 MiB total stream limit from the 256 KiB per-frame limit.
    frame = b":" + b"x" * 1021 + b"\n\n"
    assert len(frame) == 1024
    assert MAX_GENERATION_WIRE_BYTES % len(frame) == 0

    decoder = GenerationDecoder(_REQ_ID, _INST_ID, streaming=True, t_send_ns=1)
    remaining = MAX_GENERATION_WIRE_BYTES
    t_ns = 1
    while remaining > 0:
        step = min(chunk_size, remaining)
        # Align each chunk to an arbitrary byte offset inside the repeated 1024 B frame stream.
        offset = (MAX_GENERATION_WIRE_BYTES - remaining) % len(frame)
        repeats = (offset + step + len(frame) - 1) // len(frame)
        block = (frame * repeats)[offset : offset + step]
        t_ns += 1
        decoder.feed(block, observed_ns=t_ns)
        remaining -= len(block)
    assert decoder._raw_total == MAX_GENERATION_WIRE_BYTES

    with pytest.raises(LabProtocolError) as exc_info:
        decoder.feed(b"\n" * over_by, observed_ns=t_ns + 1)
    assert exc_info.value.reason == SIZE_REASON
