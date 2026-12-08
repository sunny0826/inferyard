"""Instruction-rule scoring shared by every scorer revision."""

from __future__ import annotations

import json
import re

from inferyard.contracts.json_digest import JSONRecord, JSONValue


def _display(value: JSONValue) -> str:
    return json.dumps(value, ensure_ascii=False, allow_nan=False, sort_keys=True)


def _rule(name: str, expected: JSONValue, observed: JSONValue, passed: bool) -> JSONRecord:
    return {
        "rule": name, "expected": _display(expected), "observed": _display(observed),
        "passed": passed, "reason": "matched" if passed else "not_matched",
    }


def _instruction_text(answer: str, policy: JSONRecord) -> str:
    """Apply the declared line policy once so every instruction rule shares one text."""
    norm = answer.replace("\r\n", "\n")
    lines = _instruction_lines(norm, policy)
    return "\n".join(lines) if lines else norm.strip()


def _instruction_lines(norm: str, policy: JSONRecord) -> list[str]:
    lines = norm.split("\n")
    if policy["strip_line_edges"]:
        lines = [line.strip() for line in lines]
    if policy["ignore_empty_lines"]:
        lines = [line for line in lines if line]
    return lines


def _line_edge_rules(lines: list[str], edges: list[str], kind: str) -> list[JSONRecord]:
    out: list[JSONRecord] = []
    for idx, edge in enumerate(edges, 1):
        present = idx - 1 < len(lines)
        line = lines[idx - 1] if present else ""
        matched = present and (line.startswith(edge) if kind == "prefix" else line.endswith(edge))
        out.append(_rule(f"line_{kind}:{idx}", edge, line, matched))
    return out


def _instruction_line_rules(norm: str, spec: JSONRecord, policy: JSONRecord) -> list[JSONRecord]:
    line_count = spec["nonempty_line_count"]
    prefixes, suffixes = spec.get("line_prefixes") or [], spec.get("line_suffixes") or []
    if line_count is None and not prefixes and not suffixes:
        return []
    lines = _instruction_lines(norm, policy)
    out = [_rule("nonempty_line_count", line_count, len(lines), len(lines) == line_count)] if line_count is not None else []
    out.extend(_line_edge_rules(lines, prefixes, "prefix"))
    out.extend(_line_edge_rules(lines, suffixes, "suffix"))
    return out


def _instruction_pattern_rules(norm: str, stripped: str, spec: JSONRecord) -> list[JSONRecord]:
    out: list[JSONRecord] = []
    if (min_chars := spec.get("min_chars")) is not None:
        out.append(_rule("min_chars", min_chars, len(stripped), len(stripped) >= min_chars))
    if (max_chars := spec.get("max_chars")) is not None:
        out.append(_rule("max_chars", max_chars, len(stripped), len(stripped) <= max_chars))
    for pat in spec.get("regex_matches") or ():
        matched = re.search(str(pat), norm, re.MULTILINE) is not None
        out.append(_rule("regex_matches", pat, matched, matched))
    for pat in spec.get("regex_forbidden") or ():
        matched = re.search(str(pat), norm, re.MULTILINE) is not None
        out.append(_rule("regex_forbidden", pat, matched, not matched))
    return out


def _score_instruction_rules(spec: JSONRecord, answer: str, policy: JSONRecord, *, declared_line_policy: bool) -> list[JSONRecord]:
    if declared_line_policy:
        norm = stripped = _instruction_text(answer, policy)
    else:
        norm = answer.replace("\r\n", "\n")
        stripped = norm.strip()
    rules = [_rule("nonempty_final_answer", True, bool(stripped), bool(stripped))]
    for lit in spec["literal_contains"]:
        rules.append(_rule("literal_contains", lit, lit in norm, lit in norm))
    for lit in spec["literal_forbidden"]:
        rules.append(_rule("literal_forbidden", lit, lit in norm, lit not in norm))
    line_rules = _instruction_line_rules(norm, spec, policy)
    if line_rules and line_rules[0]["rule"] == "nonempty_line_count":
        rules.append(line_rules[0])
        line_rules = line_rules[1:]
    rules.extend(_instruction_pattern_rules(norm, stripped, spec))
    rules.extend(line_rules)
    return rules
