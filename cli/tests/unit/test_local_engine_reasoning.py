from __future__ import annotations

import pytest

from inferyard.adapters.local_engines.adapter import LocalEngineAdapter


@pytest.mark.parametrize(
    ("reasoning_mode", "expected_effort"),
    [("off", "none"), ("on", "medium")],
)
def test_polystrata_request_body_maps_reasoning_mode(
    reasoning_mode: str, expected_effort: str
) -> None:
    config = {
        "engine": {"family": "polystrata", "served_model": "demo-model"},
        "generation": {"temperature": 0, "max_tokens": 512, "reasoning_mode": reasoning_mode},
    }
    body = LocalEngineAdapter.request_body(config, "hi", stream=False)
    assert body["reasoning_effort"] == expected_effort
    assert "chat_template_kwargs" not in body
