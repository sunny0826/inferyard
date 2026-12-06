"""Shared context speed wire contract regressions."""

from __future__ import annotations

import copy
from pathlib import Path
from typing import Any

import pytest

from inferyard.contracts.context_speed import validate_response
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError

GOLDEN = (
    Path(__file__).resolve().parents[3]
    / "studio/internal/inferyard/testdata/context_speed_contract.json"
)


def _resolve_targets(node: Any, parts: list[str]):
    if not parts:
        yield node
        return
    head, *rest = parts
    if head == "*":
        for item in node:
            yield from _resolve_targets(item, rest)
    elif isinstance(node, list):
        yield from _resolve_targets(node[int(head)], rest)
    else:
        yield from _resolve_targets(node[head], rest)


def _get_path(node: Any, path: str) -> Any:
    cur = node
    for part in path.lstrip("/").split("/"):
        cur = cur[int(part)] if isinstance(cur, list) else cur[part]
    return cur


def _apply_op(doc: dict[str, Any], op: dict[str, Any], resolved: dict[str, Any]) -> None:
    parts = op["path"].lstrip("/").split("/")
    kind = op["op"]
    if kind == "merge":
        for target in _resolve_targets(doc, parts):
            target.update(copy.deepcopy(op["value"]))
        return
    leaf = parts[-1]
    for parent in _resolve_targets(doc, parts[:-1]):
        key = int(leaf) if isinstance(parent, list) else leaf
        if kind == "set":
            parent[key] = copy.deepcopy(op["value"])
        elif kind == "del":
            del parent[key]
        elif kind == "copy":
            src_path = op.get("from", op["path"])
            parent[key] = copy.deepcopy(_get_path(resolved[op["from_case"]], src_path))
        else:
            raise ValueError(f"Unsupported contract patch op: {kind!r}")


def _expand_cases(raw_cases: list[dict[str, Any]]) -> list[dict[str, Any]]:
    expanded: list[dict[str, Any]] = []
    resolved: dict[str, Any] = {}
    for case in raw_cases:
        name = case["name"]
        if name in resolved:
            raise ValueError(f"Duplicate contract case name: {name!r}")
        if "response" in case:
            if "base" in case or "ops" in case:
                raise ValueError(f"Case {name!r} cannot combine response with base/ops")
            response = copy.deepcopy(case["response"])
        else:
            response = copy.deepcopy(resolved[case["base"]])
            for op in case["ops"]:
                _apply_op(response, op, resolved)
        resolved[name] = response
        expanded.append(
            {
                "name": name,
                "valid": case["valid"],
                "exit_code": case["exit_code"],
                "response": response,
            }
        )
    return expanded


CASES = _expand_cases(strict_json_loads(GOLDEN.read_text()))


@pytest.mark.parametrize("case", CASES, ids=lambda c: c["name"])
def test_shared_golden(case):
    if case["valid"]:
        validate_response(case["response"], case["exit_code"])
    else:
        with pytest.raises(ContractError):
            validate_response(case["response"], case["exit_code"])


def test_repeatable_bytes_and_checked_in_artifacts() -> None:
    import json

    from inferyard.config.bundle import require_review
    from scripts.build_context_speed_bundle import BUNDLE_NAME, MARKDOWN_NAME, REVIEW_NAME, outputs

    first = outputs()
    assert outputs() == first and set(first) == {BUNDLE_NAME, REVIEW_NAME, MARKDOWN_NAME}
    approved = json.loads((Path(__file__).resolve().parents[3] / "benchmarks/bundles" / BUNDLE_NAME).read_bytes())
    require_review(approved)
    approved["review_records"] = []
    assert approved == json.loads(first[BUNDLE_NAME])
