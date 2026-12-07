"""Strict structural validation and semantic dispatch for the unique wire contract."""

from __future__ import annotations

import json
import math
import re
from collections.abc import Callable
from dataclasses import dataclass
from enum import StrEnum
from functools import cache, lru_cache
from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

from inferyard import SCHEMA_VERSION
from inferyard._io import sha256_bytes
from inferyard.contracts.schemas import schemas_for
from inferyard.contracts.schemas_common import EXECUTION_STATES
from inferyard.errors import ContractError

_FIELD_NAME = re.compile(r"[A-Za-z_][A-Za-z0-9_]{0,63}")
_JSON_TYPES = {"object": dict, "array": list, "string": str, "integer": int, "boolean": bool, "null": type(None)}

ExecutionState = StrEnum("ExecutionState", {s.upper(): s for s in EXECUTION_STATES}, module=__name__)


class QualityState(StrEnum):
    PASS = "pass"
    FAIL = "fail"
    UNSCORABLE = "unscorable"
    NOT_SCORED = "not_scored"


@lru_cache(maxsize=1024)
def _field_suffix(key: str) -> str:
    return "." + key if _FIELD_NAME.fullmatch(key) else ".<unknown-field>"


def _field(path: str, key: str) -> str:
    return path + _field_suffix(key)


def _is_type(value: Any, kind: str) -> bool:
    t = type(value)
    return (t is int or (t is float and math.isfinite(value))) if kind == "number" else t is _JSON_TYPES[kind]


def _compile(spec: dict, nodes: dict):
    """Compile schema lookups only; validation and first-error order stay unchanged."""
    if (identity := id(spec)) in nodes:
        return nodes[identity]
    alts = spec.get("oneOf", spec.get("anyOf"))
    nodes[identity] = _compile_union(spec, alts, nodes) if alts is not None else _compile_node(spec, nodes)
    return nodes[identity]


def _compile_kind_dispatch(alternatives, branches):
    dispatch = {}
    for alt, branch in zip(alternatives, branches, strict=True):
        field = alt.get("properties", {}).get("kind", {})
        values = field.get("enum", ())
        if alt.get("type") != "object" or "kind" not in alt.get("required", ()) or field.get("type") != "string" or not values:
            return None
        for value in values:
            if type(value) is not str or value in dispatch:
                return None
            dispatch[value] = branch
    return dispatch


def _allowed_union_types(alt: dict) -> tuple[type, ...] | None:
    if "oneOf" in alt or "anyOf" in alt or "type" not in alt:
        return None
    kinds = (alt["type"],) if isinstance(alt["type"], str) else alt["type"]
    return tuple(t for k in kinds for t in ((int, float) if k == "number" else (_JSON_TYPES[k],)))


def _compile_union(spec, alternatives, nodes):
    branches = tuple(_compile(b, nodes) for b in alternatives)
    typed_branches = tuple((_allowed_union_types(a), b) for a, b in zip(alternatives, branches, strict=True))
    kind_dispatch = _compile_kind_dispatch(alternatives, branches)
    discriminators = []
    for disc in ("event_type", "category", "metric_name"):
        enums = tuple(b.get("properties", {}).get(disc, {}).get("enum", []) for b in alternatives)
        dispatch: dict | None = {}
        if all(type(item) is str for vals in enums for item in vals):
            for vals, branch in zip(enums, branches, strict=True):
                for item in dict.fromkeys(vals):
                    dispatch.setdefault(item, []).append(branch)
        else:
            dispatch = None
        discriminators.append((disc, enums, dispatch))
    one_of = "oneOf" in spec

    def validate(value, path):
        vtype = type(value)
        if vtype is float and not math.isfinite(value):
            raise ContractError(path, "does not match the allowed types or variants")
        if vtype is dict:
            for disc, enums, dispatch in discriminators:
                if disc not in value:
                    continue
                sel = value[disc]
                matches = dispatch.get(sel, ()) if dispatch is not None and type(sel) is str else [b for vals, b in zip(enums, branches, strict=True) if sel in vals]
                if len(matches) == 1:
                    matches[0](value, path)
                    return
                if not matches:
                    raise ContractError(_field(path, disc), "unsupported enum value")
            if kind_dispatch is not None and type(sel_kind := value.get("kind")) is str and (sb := kind_dispatch.get(sel_kind)) is not None:
                try:
                    sb(value, path)
                    return
                except ContractError:
                    pass
        successes = 0
        for allowed, branch in typed_branches:
            if allowed is not None and vtype not in allowed:
                continue
            try:
                branch(value, path)
                successes += 1
                if not one_of:
                    return
            except ContractError:
                pass
        if not successes or (one_of and successes != 1):
            raise ContractError(path, "does not match the allowed types or variants")

    return validate


def _compile_node(spec, nodes):
    kinds = (spec["type"],) if isinstance(spec["type"], str) else spec["type"]
    types = tuple(t for k in kinds for t in ((int, float) if k == "number" else (_JSON_TYPES[k],)))
    has_const, const = "const" in spec, spec.get("const")
    has_enum, enum = "enum" in spec, spec.get("enum")
    minimum, maximum = spec.get("minimum"), spec.get("maximum")
    exclusive_min, exclusive_max = spec.get("exclusiveMinimum"), spec.get("exclusiveMaximum")
    min_length, max_length = spec.get("minLength", 0), spec.get("maxLength")
    pattern = re.compile(spec["pattern"]) if "pattern" in spec else None
    min_items, max_items = spec.get("minItems", 0), spec.get("maxItems")
    items = _compile(spec["items"], nodes) if "items" in spec else None
    min_properties = spec.get("minProperties", 0)
    properties = {k: (_compile(c, nodes), _field_suffix(k)) for k, c in spec.get("properties", {}).items()}
    required = tuple((k, _field_suffix(k)) for k in spec.get("required", []))
    additional = spec.get("additionalProperties")
    additional_fn = _compile(additional, nodes) if isinstance(additional, dict) else (additional if callable(additional) else None)
    reject_additional = additional is False

    def validate(value, path):
        vt = type(value)
        if vt not in types or (vt is float and not math.isfinite(value)):
            raise ContractError(path, "invalid type or non-finite number")
        if has_const and value != const:
            raise ContractError(path, "must equal the fixed contract value")
        if has_enum and value not in enum:
            raise ContractError(path, "unsupported enum value")
        if vt in (int, float):
            if minimum is not None and not value >= minimum:
                raise ContractError(path, "violates minimum")
            if maximum is not None and not value <= maximum:
                raise ContractError(path, "violates maximum")
            if exclusive_min is not None and not value > exclusive_min:
                raise ContractError(path, "violates exclusiveMinimum")
            if exclusive_max is not None and not value < exclusive_max:
                raise ContractError(path, "violates exclusiveMaximum")
        elif vt is str:
            if len(value) < min_length:
                raise ContractError(path, "must not be empty")
            if max_length is not None and len(value) > max_length:
                raise ContractError(path, "string exceeds maximum length")
            if pattern is not None and pattern.fullmatch(value) is None:
                raise ContractError(path, "invalid format")
        elif vt is list:
            if len(value) < min_items:
                raise ContractError(path, "too few items")
            if max_items is not None and len(value) > max_items:
                raise ContractError(path, "too many items")
            if items is not None:
                for idx, item in enumerate(value):
                    items(item, f"{path}[{idx}]")
        elif vt is dict:
            if len(value) < min_properties:
                raise ContractError(path, "too few fields")
            for key, suffix in required:
                if key not in value:
                    raise ContractError(path + suffix, "required field missing")
            for key, item in value.items():
                if type(key) is not str:
                    raise ContractError(path, "field names must be strings")
                if (child := properties.get(key)) is not None:
                    child[0](item, path + child[1])
                elif reject_additional:
                    raise ContractError(_field(path, key), "unknown field")
                elif additional_fn is not None:
                    additional_fn(item, _field(path, key))

    return validate


@cache
def _compiled_nodes():
    nodes = {}
    for spec in schemas_for().values():
        _compile(spec, nodes)
    return nodes


def validate_value(value: Any, spec: dict | Callable, path: str) -> None:
    if callable(spec):
        spec(value, path)
        return
    (_compiled_nodes().get(id(spec)) or _compile(spec, {}))(value, path)


def _validate_regex_list(path: str, patterns: list[str]) -> None:
    for pat in patterns:
        try:
            re.compile(pat)
        except re.error as exc:
            raise ContractError(path, "invalid regex pattern") from exc


_INSTRUCTION_RULE_KEYS = (
    "literal_contains",
    "literal_forbidden",
    "nonempty_line_count",
    "min_chars",
    "max_chars",
    "regex_matches",
    "regex_forbidden",
    "line_prefixes",
    "line_suffixes",
)


def _validate_instruction_case(path: str, rules: JSONRecord) -> None:
    if not any(rules.get(k) not in (None, [], ()) for k in _INSTRUCTION_RULE_KEYS):
        raise ContractError(path + ".rules", "at least one rule required")
    lo, hi = rules.get("min_chars"), rules.get("max_chars")
    if lo is not None and hi is not None and lo > hi:
        raise ContractError(path + ".rules", "min_chars must not exceed max_chars")
    for key in ("regex_matches", "regex_forbidden"):
        _validate_regex_list(path + ".rules." + key, rules.get(key) or [])
    line_count = rules["nonempty_line_count"]
    for key in ("line_prefixes", "line_suffixes"):
        items = rules.get(key)
        if line_count is not None and items and len(items) != line_count:
            raise ContractError(path + ".rules." + key, "line rule count differs from nonempty_line_count")


def bundle_invariants(data: JSONRecord) -> None:
    ids: set[str] = set()
    for index, case in enumerate(data["cases"]):
        path, rules = f"bundle.cases[{index}]", case["rules"]
        if case["case_id"] in ids:
            raise ContractError(path + ".case_id", "duplicate case_id")
        ids.add(case["case_id"])
        if case["category"] == "instruction":
            _validate_instruction_case(path, rules)
        else:
            for key, field in rules["fields"].items():
                if not _is_type(field["value"], field["type"]):
                    raise ContractError(_field(path + ".rules.fields", key), "reference value does not match declared type")


def _event_invariants(data: dict) -> None:
    kind, payload = data["event_type"], data["data"]
    if kind not in ("idle_observed", "native_observed", "run_stopped") and data["request_id"] is None:
        raise ContractError("event.request_id", "required for request events")
    if kind == "request_started" and data["phase"] == "formal":
        for key in ("case_id", "plan_index"):
            if payload[key] is None:
                raise ContractError("event.data." + key, "required for formal requests")
    if kind in ("idle_observed", "lab_usage"):
        from inferyard.contracts.lab import validate_event

        validate_event(kind, payload)
    if kind == "request_finished":
        start, end = payload["t_send_ns"], payload["t_terminal_ns"]
        if end < start or data["monotonic_ns"] < end:
            raise ContractError("event.data.t_terminal_ns", "invalid monotonic ordering")
        for key in ("t_first_content_ns", "t_first_answer_ns"):
            if payload[key] is not None and not start <= payload[key] <= end:
                raise ContractError("event.data." + key, "outside request interval")
        content, answer = payload["t_first_content_ns"], payload["t_first_answer_ns"]
        if answer is not None and (content is None or answer < content):
            raise ContractError("event.data.t_first_answer_ns", "precedes first content")
        completed = payload["execution_state"] == "completed"
        if completed and (not payload["protocol_complete"] or payload["raw_finish_reason"] not in ("stop", "length") or payload["error_category"] is not None):
            raise ContractError("event.data.execution_state", "completed requires valid termination")
        if not completed and payload["error_category"] is None:
            raise ContractError("event.data.error_category", "required for abnormal termination")
        if payload["budget_exhausted"] != (payload["raw_finish_reason"] == "length"):
            raise ContractError("event.data.budget_exhausted", "inconsistent finish reason")
    if kind == "score" and payload["quality_state"] == "unscorable" and not payload["reason"]:
        raise ContractError("event.data.reason", "required for unscorable output")


def _sample_invariants(data: dict) -> None:
    if data["read_finished_ns"] < data["read_started_ns"]:
        raise ContractError("sample.read_finished_ns", "precedes read start")
    if (data["value"] is None) != (data["missing_reason"] is not None):
        raise ContractError("sample.missing_reason", "required exactly when value is missing")
    if data["metric_name"] == "service_rss" and data["value"] is not None and (data["server_pid"] is None or data["process_start_ticks"] is None):
        raise ContractError("sample.server_pid", "RSS value requires process identity")


def _rate_invariants(rate: dict, path: str) -> None:
    if rate["numerator"] > rate["denominator"]:
        raise ContractError(path, "numerator exceeds denominator")
    if rate["value"] is None:
        if rate["reason"] is None:
            raise ContractError(path + ".reason", "required for missing rate")
    elif rate["denominator"] == 0 or rate["reason"] is not None or not math.isclose(rate["value"], rate["numerator"] / rate["denominator"], rel_tol=1e-12, abs_tol=1e-12):
        raise ContractError(path + ".value", "inconsistent rate")


def validate_document(kind: str, data: Any) -> None:
    from inferyard.contracts.validation_cache import record_validated, validation_key

    cache_obj, key = validation_key(kind, data)
    if cache_obj is not None and key in cache_obj:
        return
    if type(data) is not dict or type(data.get("schema_version")) is not int or data["schema_version"] != SCHEMA_VERSION:
        raise ContractError(kind + ".schema_version", "unsupported schema version; explicit migration required")
    schemas = schemas_for()
    if kind not in schemas:
        raise ContractError(kind, "unknown document kind")
    spec = schemas[kind]
    if kind in ("config", "config_input"):
        from inferyard.contracts.engine_profiles import is_local

        idx = 2 if is_local(data) else (1 if isinstance(data.get("engine"), dict) and data["engine"].get("adapter") in ("kvmem", "ninfer") else 0)
        spec = spec["oneOf"][idx]
    validate_value(data, spec, kind)
    from inferyard.contracts.contracts_experiment import validate_semantics

    validate_semantics(kind, data)
    record_validated(cache_obj, key)


def strict_json_loads(text: str) -> Any:
    def pairs(items):
        if len(result := dict(items)) != len(items):
            raise ContractError("document", "duplicate JSON key")
        return result

    def bad_constant(_):
        raise ContractError("document", "non-finite JSON number")

    def finite_float(value):
        if not math.isfinite(number := float(value)):
            raise ContractError("document", "non-finite JSON number")
        return number

    try:
        return json.loads(text, object_pairs_hook=pairs, parse_constant=bad_constant, parse_float=finite_float)
    except (json.JSONDecodeError, RecursionError) as exc:
        raise ContractError("document", "invalid JSON syntax or nesting") from exc


def json_bytes(value) -> bytes:
    return (json.dumps(value, ensure_ascii=False, allow_nan=False, sort_keys=True, separators=(",", ":")) + "\n").encode("utf-8")


@dataclass(frozen=True, slots=True)
class Document:
    """Detached, validated wire record; mutations of input/output cannot alter it."""

    kind: str
    _json: str

    def __post_init__(self):
        validate_document(self.kind, strict_json_loads(self._json))

    @classmethod
    def parse(cls, kind: str, data: Any) -> Document:
        validate_document(kind, data)
        doc = object.__new__(cls)
        object.__setattr__(doc, "kind", kind)
        object.__setattr__(doc, "_json", json.dumps(data, ensure_ascii=False, allow_nan=False, sort_keys=True, separators=(",", ":")))
        return doc

    def to_dict(self) -> dict:
        return json.loads(self._json)

    def to_bytes(self) -> bytes:
        return (self._json + "\n").encode("utf-8")

    def sha256(self) -> str:
        return sha256_bytes(self.to_bytes())


def validated_dict(kind: str, data: Any) -> dict:
    """Reuse only an immutable same-kind Document, never a mutable dict's history."""
    if type(data) is Document and data.kind == kind:
        return data.to_dict()
    validate_document(kind, data)
    return data
