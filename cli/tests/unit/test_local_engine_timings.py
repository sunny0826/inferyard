"""Local llama.cpp and Strata runs record their final native `timings`."""

import asyncio
import json

import httpx

from inferyard.adapters.local_engines.adapter import LocalEngineAdapter
from inferyard.contracts.engine_timing import SERVER_DEFINITION, STRATA_DEFINITION

TIMINGS = {"cache_n": 0, "prompt_n": 28, "prompt_ms": 400.0, "predicted_n": 11, "predicted_ms": 250.0, "predicted_per_second": 17.5}


def _stream(request):
    chunks = [
        {"choices": [{"index": 0, "delta": {"content": "hi"}, "finish_reason": None}]},
        {"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}], "timings": TIMINGS},
        {"choices": [], "usage": {"prompt_tokens": 28, "completion_tokens": 11}},
    ]
    body = "".join(f"data: {json.dumps(c)}\n\n" for c in chunks) + "data: [DONE]\n\n"
    return httpx.Response(200, content=body.encode())


def _events(definition):
    adapter = LocalEngineAdapter("http://127.0.0.1:1", transport=httpx.MockTransport(_stream))
    adapter.capture_arrivals, adapter.queue_ready = True, True
    adapter.timing_definition = definition
    events = []
    body = {"model": "m", "messages": [], "stream": True}

    async def go():
        try:
            await adapter.generate(body, 5, lambda kind, data, ts: events.append((kind, data)))
        finally:
            await adapter.close()

    asyncio.run(go())
    return [data for kind, data in events if kind == "engine_timings"]


def test_llama_cpp_records_final_server_timings():
    (record,) = _events(SERVER_DEFINITION)
    assert record["definition"] == SERVER_DEFINITION and record["final"] is True
    assert record["predicted_n"] == 11 and record["missing_reason"] is None


def test_strata_records_final_server_timings():
    (record,) = _events(STRATA_DEFINITION)
    assert record["definition"] == STRATA_DEFINITION and record["final"] is True
    assert record["predicted_n"] == 11 and record["missing_reason"] is None
    assert record["predicted_per_second"] == 17.5


def test_other_families_record_nothing():
    assert _events(None) == []
