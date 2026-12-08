"""Objective scoring & offline scoring revision without execution, repair, network, or judges."""

from __future__ import annotations

import hashlib
import json
import math
import re
import unicodedata
from collections.abc import Callable
from copy import deepcopy
from decimal import MAX_EMAX, MIN_EMIN, Decimal, DecimalException, localcontext
from typing import Protocol

from inferyard import SCHEMA_VERSION
from inferyard.contracts.bundle import pointer, validate_case
from inferyard.contracts.json_digest import JSONRecord, JSONRows, JSONValue, SCORER_VERSION
from inferyard.contracts.validation import strict_json_loads, validate_document
from inferyard.errors import ContractError, EvidenceError

from inferyard.analysis.scoring_instruction import _display, _rule, _score_instruction_rules

type _CanonicalKey = (
    tuple[str, bool]
    | tuple[str, Decimal]
    | tuple[str, int]
    | tuple[str, str]
    | tuple[str, tuple[_CanonicalKey, ...]]
    | tuple[str, tuple[tuple[str, _CanonicalKey], ...]]
)


class _SchemaValidator(Protocol):
    def is_valid(self, instance: JSONValue) -> bool: ...


class _ScoreFn(Protocol):
    def __call__(
        self, case: JSONRecord, answer: str, policy: JSONRecord, *, finish_reason: str | None = None,
    ) -> JSONRecord: ...


class _IdentityFn(Protocol):
    def __call__(self) -> str: ...

CATEGORIES = ("instruction", "extraction", "qa", "math", "classification", "structured", "performance", "svg")
REVISION_VERSION = "phase2.v2"
LEGACY_VERSION = "phase2.v1"
SUPPORTED_VERSIONS = (SCORER_VERSION, REVISION_VERSION, LEGACY_VERSION)


def _declared_line_policy(version: str) -> bool:
    """phase2.v3 onward applies answer_policy to every instruction rule, not only line edges."""
    return version == SCORER_VERSION
_TYPE_MAP = {"string": str, "integer": int, "boolean": bool, "null": type(None)}
_CJK = r"[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]"
_QUOTE_PAIRS = (('"', '"'), ("'", "'"), ("“", "”"), ("‘", "’"), ("《", "》"), ("「", "」"), ("『", "』"))
_MD_WRAPPERS = ("**", "__", "`")
_TRAILING_PUNCT = "。.!！?？;；"
_NUM_PATTERN = r"([+-]?(?:[0-9]{1,3}(?:,[0-9]{3})+(?:\.[0-9]*)?|[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?)"


def scorer_hash(version=SCORER_VERSION):
    return hashlib.sha256(f"inferyard.scorer:{version}".encode("utf-8")).hexdigest()


def _canonical_key(value: JSONValue, *, unordered_arrays: bool = False) -> _CanonicalKey:
    if type(value) is bool:
        return ("bool", value)
    if type(value) in (int, float):
        return ("num", Decimal(0) if value == 0 else Decimal(str(value)))
    if value is None:
        return ("null", 0)
    if type(value) is str:
        return ("str", value)
    if type(value) is dict:
        pairs = sorted((str(k), _canonical_key(v, unordered_arrays=unordered_arrays)) for k, v in value.items())
        return ("dict", tuple(pairs))
    if type(value) is list:
        items = [_canonical_key(v, unordered_arrays=unordered_arrays) for v in value]
        return ("bag", tuple(sorted(items))) if unordered_arrays else ("list", tuple(items))
    return ("other", repr(value))


def typed_equal(left: JSONValue, right: JSONValue, *, unordered_arrays: bool = False) -> bool:
    if unordered_arrays:
        return _canonical_key(left, unordered_arrays=True) == _canonical_key(right, unordered_arrays=True)
    if type(left) in (int, float) and type(right) in (int, float):
        return left == right
    if type(left) is not type(right):
        return False
    if type(left) is dict:
        return left.keys() == right.keys() and all(typed_equal(left[k], right[k]) for k in left)
    if type(left) is list:
        return len(left) == len(right) and all(typed_equal(a, b) for a, b in zip(left, right, strict=True))
    return left == right


def _strip_outer_md(text: str) -> str:
    s = text.strip()
    for w in _MD_WRAPPERS:
        n = len(w)
        if len(s) > 2 * n and s.startswith(w) and s.endswith(w) and w not in s[n:-n]:
            return s[n:-n].strip()
    return s


def _normalize_zh_strict(text: str) -> str:
    s = _strip_outer_md(unicodedata.normalize("NFKC", text).strip().rstrip(_TRAILING_PUNCT).strip())
    for _ in range(2):
        prev = s
        s = s.rstrip(_TRAILING_PUNCT).strip()
        for left, right in _QUOTE_PAIRS:
            if len(s) >= 2 and s[0] == left and s[-1] == right:
                s = s[1:-1].strip()
        if s == prev:
            break
    s = re.sub(r"\s+", " ", s)
    s = re.sub(rf"(?<={_CJK})\s+", "", s)
    return re.sub(rf"\s+(?={_CJK})", "", s)


def _typed(value, expected):
    if expected == "number":
        return type(value) is int or (type(value) is float and math.isfinite(value))
    return type(value) is _TYPE_MAP[expected]


def _parse(answer):
    try:
        return True, strict_json_loads(answer)
    except ContractError:
        return False, None


def _empty(category, identity):
    return {
        "schema_version": SCHEMA_VERSION, "category": category,
        "scorer_id": f"{category}.{SCORER_VERSION}", "scorer_version": SCORER_VERSION,
        "scorer_sha256": identity, "quality_state": "fail", "format_ok": None, "content_ok": False,
        "rule_results": [], "explanation": "required_rule_failed", "reason": None,
        "json_parse_ok": None, "schema_ok": None, "field_results": [], "constraint_results": [],
        "expected_label": None, "predicted_label": None,
    }


def _extraction_field_rules(spec: JSONRecord, value: JSONRecord) -> tuple[bool, list[JSONRecord]]:
    keys, expected = set(value), set(spec["fields"])
    fields_ok = expected <= keys and (spec["allow_extra_fields"] or keys == expected)
    out = [_rule("field_set", sorted(expected), sorted(keys), fields_ok)]
    types_ok = True
    for k, f in spec["fields"].items():
        type_ok = k in value and _typed(value[k], f["type"])
        types_ok = types_ok and type_ok
        out.append(_rule(f"type:{k}", f["type"], type(value.get(k)).__name__, type_ok))
        out.append(_rule(f"value:{k}", f["value"], value.get(k), type_ok and value[k] == f["value"]))
    return bool(fields_ok and types_ok), out


def _extraction_field_results(spec: JSONRecord, parsed: bool, value: JSONValue) -> list[JSONRecord]:
    is_obj = parsed and type(value) is dict
    results: list[JSONRecord] = []
    for name, field in spec["fields"].items():
        ok = is_obj and name in value and _typed(value[name], field["type"]) and value[name] == field["value"]
        results.append({"path": "/" + name.replace("~", "~0").replace("/", "~1"), "passed": bool(ok)})
    return results


def _score_extraction_rules(spec: JSONRecord, answer: str) -> tuple[bool, bool, list[JSONRecord], list[JSONRecord]]:
    rules = [_rule("nonempty_final_answer", True, bool(answer.strip()), bool(answer.strip()))]
    parsed, value = _parse(answer)
    format_ok = parsed and type(value) is dict
    rules.append(_rule("json_object", True, format_ok, format_ok))
    if format_ok:
        format_ok, field_rules = _extraction_field_rules(spec, value)
        rules.extend(field_rules)
    return parsed, format_ok, rules, _extraction_field_results(spec, parsed, value)


def _score_rules(case: JSONRecord, answer: str, policy: JSONRecord, result: JSONRecord, *, declared_line_policy: bool) -> None:
    spec = case["rules"]
    if case["category"] == "instruction":
        rules = _score_instruction_rules(spec, answer, policy, declared_line_policy=declared_line_policy)
        format_ok, content_ok = None, all(r["passed"] for r in rules)
        result["constraint_results"] = [{"rule": r["rule"], "passed": r["passed"]} for r in rules if r["rule"] != "nonempty_final_answer"]
    else:
        parsed, format_ok, rules, field_results = _score_extraction_rules(spec, answer)
        content_ok = bool(format_ok and all(r["passed"] for r in rules))
        result["json_parse_ok"], result["schema_ok"], result["field_results"] = parsed, format_ok, field_results
    passed = all(r["passed"] for r in rules)
    result.update(
        quality_state="pass" if passed else "fail", format_ok=format_ok, content_ok=content_ok,
        rule_results=rules,
        explanation="all_required_rules_matched" if passed else "required_rule_failed", reason=None,
    )


def _qa(case: JSONRecord, answer: str, result: JSONRecord) -> None:
    rules = case["rules"]
    mode = rules["normalization"]

    def norm(text: str) -> str:
        if mode == "zh_strict":
            return _normalize_zh_strict(text)
        return (unicodedata.normalize("NFKC", text) if mode == "nfkc_strip" else text).strip()

    obs = norm(answer)
    result["rule_results"] = [_rule("exact_match", rules["answers"], obs, obs in [norm(v) for v in rules["answers"]])]


def _math(case: JSONRecord, answer: str, result: JSONRecord) -> None:
    rules = case["rules"]
    raw = _strip_outer_md(unicodedata.normalize("NFKC", answer).strip().rstrip("。").strip()).rstrip("。").strip()
    primary_unit = unicodedata.normalize("NFKC", rules["unit"])
    if primary_unit and not primary_unit.endswith(".") and raw.endswith("."):
        raw = raw[:-1].strip()
    units = list(dict.fromkeys(unicodedata.normalize("NFKC", u) for u in (rules["unit"], *(rules.get("unit_aliases") or ()))))
    units.sort(key=len, reverse=True)
    unit_pattern = "(?:" + "|".join(re.escape(u) for u in units) + ")"
    match = re.fullmatch(_NUM_PATTERN + r"\s*" + unit_pattern, raw)
    passed, observed = False, None
    if match:
        try:
            actual, expected = Decimal(match[1].replace(",", "")), Decimal(str(rules["expected"]))
            absolute, relative = Decimal(str(rules["absolute_tolerance"])), Decimal(str(rules["relative_tolerance"]))
            with localcontext() as ctx:
                ctx.prec = 32 + 2 * sum(len(v.as_tuple().digits) + abs(v.as_tuple().exponent) for v in (expected, absolute, relative))
                ctx.Emax, ctx.Emin = MAX_EMAX, MIN_EMIN
                tol = max(absolute, relative * abs(expected))
                passed = actual.is_finite() and expected - tol <= actual <= expected + tol
            observed = str(actual)
        except DecimalException, OverflowError:
            pass
    result["format_ok"] = bool(match)
    result["rule_results"] = [_rule("numeric_with_unit", rules["expected"], observed, passed)]


def _strip_single_quotes(text: str, labels: list[str]) -> str | None:
    for left, right in _QUOTE_PAIRS:
        if len(text) >= 2 and text[0] == left and text[-1] == right:
            inner = text[1:-1].strip().rstrip("。").strip()
            if inner in labels:
                return inner
    return None


def _match_classification_label(answer: str, labels: list[str]) -> str | None:
    raw = answer.strip()
    if raw in labels:
        return raw
    for text in (raw, unicodedata.normalize("NFKC", raw)):
        cand = _strip_outer_md(text.rstrip("。").strip()).rstrip("。").strip()
        if cand in labels:
            return cand
        if (quoted := _strip_single_quotes(cand, labels)) is not None:
            return quoted
    return None


def _classification(case: JSONRecord, answer: str, result: JSONRecord) -> None:
    rules = case["rules"]
    pred = _match_classification_label(answer, rules["labels"])
    result.update(expected_label=rules["expected"], predicted_label=pred, format_ok=pred is not None)
    result["rule_results"] = [_rule("label", rules["expected"], pred, pred == rules["expected"])]


def _structured(case: JSONRecord, answer: str, result: JSONRecord, validator: _SchemaValidator) -> None:
    rules = case["rules"]
    unordered = rules["array_matching"] == "unordered"
    parsed, value = _parse(answer)
    schema_ok = parsed and validator.is_valid(value)
    result.update(json_parse_ok=parsed, schema_ok=bool(schema_ok), format_ok=bool(schema_ok))
    result["rule_results"] = [_rule("json_parse", True, parsed, parsed), _rule("json_schema", True, bool(schema_ok), schema_ok)]
    for path in rules["fields"]:
        observed, passed = None, False
        if parsed:
            try:
                observed = pointer(value, path)
                passed = typed_equal(observed, pointer(rules["expected"], path), unordered_arrays=unordered)
            except KeyError, IndexError:
                pass
        result["field_results"].append({"path": path, "passed": passed})
        result["rule_results"].append(_rule(f"field:{path}", pointer(rules["expected"], path), observed, passed))


SCORERS = {"qa": _qa, "math": _math, "classification": _classification}


def _identify(result: JSONRecord, identity: str, version: str) -> JSONRecord:
    result.update(scorer_id=f"{result['category']}.{version}", scorer_version=version, scorer_sha256=identity)
    return result


def _revise(result: JSONRecord, identity: str) -> JSONRecord:
    if result["category"] == "math":
        numeric = result["rule_results"][0]
        result["rule_results"] = [
            _rule("numeric_unit_format", True, result["format_ok"], result["format_ok"]),
            {**numeric, "rule": "numeric_tolerance_match"},
            *result["rule_results"][1:],
        ]
    return _identify(result, identity, REVISION_VERSION)


def _score_prepared(
    case: JSONRecord, answer: str, policy: JSONRecord, identity: str,
    validator: _SchemaValidator | None, *, declared_line_policy: bool = True,
) -> JSONRecord:
    cat = case["category"]
    result = _empty(cat, identity)
    if cat in ("instruction", "extraction"):
        _score_rules(case, answer, policy, result, declared_line_policy=declared_line_policy)
    elif cat in ("performance", "svg"):
        result.update(quality_state="not_applicable", content_ok=None, explanation=f"{cat}_task_without_quality_score")
    else:
        _structured(case, answer, result, validator) if cat == "structured" else SCORERS[cat](case, answer, result)
        passed = bool(result["rule_results"]) and all(r["passed"] for r in result["rule_results"])
        result.update(
            quality_state="pass" if passed else "fail", content_ok=passed,
            explanation="all_required_rules_matched" if passed else "required_rule_failed",
        )
    return result


def _mark_truncated(result: JSONRecord, cat: str, finish_reason: str | None) -> JSONRecord:
    if cat not in ("performance", "svg") and finish_reason == "length":
        result["rule_results"].append(_rule("complete_output", True, False, False))
        result.update(quality_state="fail", content_ok=False, explanation="output_truncated")
    return result


class ScoringContext:
    """One command's identities and detached rules; never a path/global cache."""

    def __init__(self) -> None:
        self._identities: dict[str, str] = {}
        self._cases: dict[str, tuple[JSONRecord, _SchemaValidator | None]] = {}

    def identity(self, version: str = SCORER_VERSION) -> str:
        if version not in self._identities:
            if version not in SUPPORTED_VERSIONS:
                raise EvidenceError("unsupported_rescore_version")
            self._identities[version] = scorer_hash(version)
        return self._identities[version]

    def prepare(self, cases: JSONRows) -> None:
        for case in cases:
            cid = str(case["case_id"])
            if (prev := self._cases.get(cid)) is not None and prev[0] == case:
                continue
            validate_case(case)
            frozen = deepcopy(case)
            validator = None
            if frozen["category"] == "structured":
                from jsonschema import Draft202012Validator

                validator = Draft202012Validator(frozen["rules"]["json_schema"])
            self._cases[cid] = frozen, validator

    def score(
        self, case_id: str, answer: str, policy: JSONRecord,
        version: str = SCORER_VERSION, *, finish_reason: str | None = None,
    ) -> JSONRecord:
        case, validator = self._cases[case_id]
        declared = _declared_line_policy(version)
        result = _score_prepared(
            case, answer, policy, self.identity(), validator, declared_line_policy=declared,
        )
        _mark_truncated(result, case["category"], finish_reason)
        return _revise(result, self.identity(version)) if version != SCORER_VERSION else result

    def missing(self, category: str, reason: str, version: str = SCORER_VERSION) -> JSONRecord:
        result = _empty(category, self.identity())
        result.update(
            quality_state="not_applicable" if category in ("performance", "svg") else "unscorable",
            content_ok=None, explanation=reason, reason=reason,
        )
        return _identify(result, self.identity(version), version) if version != SCORER_VERSION else result


def score_case(
    case: JSONRecord, answer: str, policy: JSONRecord, *,
    version: str = SCORER_VERSION, finish_reason: str | None = None,
) -> JSONRecord:
    ctx = ScoringContext()
    ctx.prepare([case])
    result = ctx.score(case["case_id"], answer, policy, version, finish_reason=finish_reason)
    validate_document("score", result)
    return result


def unscorable(category: str, reason: str, *, version: str = SCORER_VERSION) -> JSONRecord:
    result = ScoringContext().missing(category, reason, version)
    validate_document("score", result)
    return result


def _score_revision(
    case: JSONRecord, answer: str, policy: JSONRecord, *, finish_reason: str | None = None,
) -> JSONRecord:
    return score_case(case, answer, policy, version=REVISION_VERSION, finish_reason=finish_reason)


def _hash_revision(*, original_hash: str | None = None) -> str:
    del original_hash
    return scorer_hash(REVISION_VERSION)


def _unscorable_revision(category: str, reason: str) -> JSONRecord:
    return unscorable(category, reason, version=REVISION_VERSION)


def _score_legacy(
    case: JSONRecord, answer: str, policy: JSONRecord, *, finish_reason: str | None = None,
) -> JSONRecord:
    return score_case(case, answer, policy, version=LEGACY_VERSION, finish_reason=finish_reason)


def _hash_legacy(*, original_hash: str | None = None) -> str:
    del original_hash
    return scorer_hash(LEGACY_VERSION)


def _unscorable_legacy(category: str, reason: str) -> JSONRecord:
    return unscorable(category, reason, version=LEGACY_VERSION)


_RESOLVERS: dict[str, tuple[_ScoreFn, _IdentityFn, Callable[[str, str], JSONRecord]]] = {
    SCORER_VERSION: (score_case, scorer_hash, unscorable),
    REVISION_VERSION: (_score_revision, _hash_revision, _unscorable_revision),
    LEGACY_VERSION: (_score_legacy, _hash_legacy, _unscorable_legacy),
}


def resolve(
    version: str,
) -> tuple[_ScoreFn, _IdentityFn, Callable[[str, str], JSONRecord]]:
    if version not in _RESOLVERS:
        raise EvidenceError("unsupported_rescore_version")
    return _RESOLVERS[version]
