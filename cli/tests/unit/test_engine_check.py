"""Shared CLI/Studio engine_check wire contract checks."""

from __future__ import annotations

import copy
import json
from pathlib import Path
from typing import Any

import jsonschema
import pytest

from inferyard.contracts.schemas import export_schema


def _expand_samples(raw_samples: list[dict[str, Any]]) -> list[dict[str, Any]]:
    expanded: list[dict[str, Any]] = []
    resolved: dict[str, Any] = {}
    for sample in raw_samples:
        name = sample["name"]
        if name in resolved:
            raise ValueError(f"Duplicate contract sample name: {name!r}")
        if "response" in sample:
            if "base" in sample or "ops" in sample:
                raise ValueError(f"Sample {name!r} cannot combine response with base/ops")
            response = copy.deepcopy(sample["response"])
        else:
            response = copy.deepcopy(resolved[sample["base"]])
            for op in sample["ops"]:
                parts = op["path"].lstrip("/").split("/")
                parent = response
                for part in parts[:-1]:
                    parent = parent[int(part)] if isinstance(parent, list) else parent[part]
                key = int(parts[-1]) if isinstance(parent, list) else parts[-1]
                if op["op"] == "set":
                    parent[key] = copy.deepcopy(op["value"])
                elif op["op"] == "del":
                    del parent[key]
                else:
                    raise ValueError(f"Unsupported contract patch op: {op['op']!r}")
        resolved[name] = response
        expanded.append(
            {
                "name": name,
                "valid": sample["valid"],
                "exit_code": sample["exit_code"],
                "response": response,
            }
        )
    return expanded


def test_contract_golden_samples_match_the_schema():
    raw_samples = json.loads(
        (
            Path(__file__).resolve().parents[3]
            / "studio"
            / "internal"
            / "inferyard"
            / "testdata"
            / "engine_check_contract.json"
        ).read_text()
    )
    samples = _expand_samples(raw_samples)
    assert samples
    for sample in samples:
        if sample["valid"]:
            jsonschema.validate(sample["response"], export_schema("engine_check"))
        else:
            with pytest.raises(jsonschema.ValidationError):
                jsonschema.validate(sample["response"], export_schema("engine_check"))
