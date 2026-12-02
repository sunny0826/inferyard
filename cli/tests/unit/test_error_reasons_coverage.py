"""AST coverage and prefix-stripping contract tests for SAFE_REASONS."""

from __future__ import annotations

import ast
import re
from pathlib import Path

from inferyard.contracts.error_reasons import SAFE_REASONS, SAFE_REASONS_C, safe_reason
from inferyard.contracts.error_reasons_catalog_a import SAFE_REASONS_A
from inferyard.contracts.error_reasons_catalog_b import SAFE_REASONS_B
from inferyard.errors import EvidenceError, PreflightError

SRC_ROOT = Path(__file__).resolve().parents[2] / "src" / "inferyard"
SNAKE_CASE = re.compile(r"^[a-z0-9_]+$")


def _extract_static_prefix(node: ast.expr) -> str | None:
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        raw = node.value
        return raw.split(":", 1)[0].strip() if ":" in raw else raw
    if (
        isinstance(node, ast.JoinedStr)
        and node.values
        and isinstance(node.values[0], ast.Constant)
        and isinstance(node.values[0].value, str)
        and ":" in node.values[0].value
    ):
        return node.values[0].value.split(":", 1)[0].strip()
    if (
        isinstance(node, ast.BinOp)
        and isinstance(node.op, ast.Add)
        and isinstance(node.left, ast.Constant)
        and isinstance(node.left.value, str)
        and ":" in node.left.value
    ):
        return node.left.value.split(":", 1)[0].strip()
    return None


def test_all_preflight_and_evidence_error_literals_are_registered() -> None:
    missing: list[str] = []
    for path in sorted(SRC_ROOT.rglob("*.py")):
        tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
        rel = path.relative_to(SRC_ROOT.parent)
        for node in ast.walk(tree):
            if not (isinstance(node, ast.Raise) and isinstance(node.exc, ast.Call)):
                continue
            func_name = ast.unparse(node.exc.func)
            if not func_name.endswith(("PreflightError", "EvidenceError")) or not node.exc.args:
                continue
            code = _extract_static_prefix(node.exc.args[0])
            if code is not None and code not in SAFE_REASONS:
                missing.append(f"{rel}:{node.lineno}: {func_name}({code!r})")
    assert not missing, "Unregistered PreflightError/EvidenceError codes:\n" + "\n".join(missing)


def test_safe_reasons_shards_are_disjoint_and_snake_case() -> None:
    assert len(SAFE_REASONS) == len(SAFE_REASONS_A) + len(SAFE_REASONS_B) + len(SAFE_REASONS_C)
    bad = [code for code in SAFE_REASONS if not SNAKE_CASE.fullmatch(code)]
    assert not bad, f"Non-snake_case reasons in SAFE_REASONS: {bad}"


def test_safe_reason_preserves_registered_codes_and_colon_prefixes() -> None:
    assert safe_reason(PreflightError("context_budget_exceeded"), "preflight_blocked") == (
        "context_budget_exceeded"
    )
    assert safe_reason(
        EvidenceError("conflicting_verify_artifacts:export,public"), "evidence_error"
    ) == "conflicting_verify_artifacts"
    assert safe_reason(
        PreflightError("local_engine_discovery_failed: connection refused"), "preflight_blocked"
    ) == "local_engine_discovery_failed"
    assert safe_reason(EvidenceError("fixture_ENOSPC"), "evidence_io_error") == "evidence_io_error"
    assert safe_reason(
        PreflightError("unregistered_os_failure: /private/secret/path"), "preflight_blocked"
    ) == "preflight_blocked"
