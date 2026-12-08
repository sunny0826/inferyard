"""One active wire contract, exported as JSON Schema Draft 2020-12."""

from __future__ import annotations

import json
import re
from collections import Counter, defaultdict
from copy import deepcopy
from functools import cache
from typing import TYPE_CHECKING

from inferyard import SCHEMA_VERSION
from inferyard.contracts.schemas_common import VERSION, obj

if TYPE_CHECKING:
    from collections.abc import Mapping

    from inferyard.contracts.json_digest import JSONValue
from inferyard.contracts.schemas_config import (
    CONFIG,
    CONFIG_INPUT,
    LAB_CONFIG,
    LAB_CONFIG_INPUT,
)
from inferyard.contracts.schemas_config import CONFIG_DEFAULTS as CONFIG_DEFAULTS
from inferyard.contracts.schemas_tasks import BUNDLE, SCORE
from inferyard.contracts.schemas_tasks import CASE as CASE
from inferyard.contracts.schemas_tasks import CASE_BASE as CASE_BASE

_MAP_CHILD_KEYWORDS = ("properties", "patternProperties")
_SINGLE_CHILD_KEYWORDS = (
    "items",
    "additionalProperties",
    "if",
    "then",
    "else",
    "propertyNames",
    "not",
    "contains",
)
_LIST_CHILD_KEYWORDS = ("oneOf", "anyOf", "allOf", "prefixItems")
_MIN_DEF_LINES = 6
_MIN_DEF_SAVINGS = 4
_NON_IDENT = re.compile(r"[^a-z0-9_]+")
_PRIMITIVE_NAMES = (
    ({"type": "string", "minLength": 1}, "non_empty_string"),
    ({"type": "string", "pattern": r"^[a-f0-9]{64}$"}, "sha256"),
    ({"type": "string", "pattern": r"^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$"}, "identifier"),
    ({"type": "integer", "minimum": 0}, "non_negative_integer"),
    ({"type": "integer", "minimum": 1}, "positive_integer"),
    ({"type": "number", "minimum": 0}, "non_negative_number"),
    ({"type": "number", "minimum": 0, "maximum": 1}, "fraction"),
)


def _wire_spec(protocol):
    """Attach the common envelope without changing a protocol definition ID."""
    return obj(
        {**protocol["properties"], "schema_version": VERSION},
        list(dict.fromkeys(["schema_version", *protocol["required"]])),
    )


def _canon(node) -> str:
    return json.dumps(node, ensure_ascii=False, sort_keys=True, separators=(",", ":"))


def _rendered_lines(node) -> int:
    return len(json.dumps(node, ensure_ascii=False, indent=2).splitlines())


def _iter_children(node):
    if not isinstance(node, dict):
        return
    for key, value in node.items():
        if key in _MAP_CHILD_KEYWORDS and isinstance(value, dict):
            for prop_name, child in value.items():
                if isinstance(child, dict):
                    yield "prop", prop_name, child
        elif key in _SINGLE_CHILD_KEYWORDS and isinstance(value, dict):
            yield "kw", key, value
        elif key in _LIST_CHILD_KEYWORDS and isinstance(value, list):
            for child in value:
                if isinstance(child, dict):
                    yield "kw", key, child


def _rewrite_refs(node, names: dict[str, str], *, is_root: bool = False):
    if not isinstance(node, dict):
        return deepcopy(node)
    if not is_root:
        key = _canon(node)
        if key in names:
            return {"$ref": f"#/$defs/{names[key]}"}
    out = {}
    for key, value in node.items():
        if key in _MAP_CHILD_KEYWORDS and isinstance(value, dict):
            out[key] = {k: _rewrite_refs(v, names) for k, v in value.items()}
        elif key in _SINGLE_CHILD_KEYWORDS and isinstance(value, dict):
            out[key] = _rewrite_refs(value, names)
        elif key in _LIST_CHILD_KEYWORDS and isinstance(value, list):
            out[key] = [_rewrite_refs(item, names) for item in value]
        else:
            out[key] = deepcopy(value)
    return out


def _clean_ident(name: str) -> str:
    return _NON_IDENT.sub("_", name.lower()).strip("_")


def _singularize(name: str) -> str:
    if name.endswith("ies") and len(name) > 4:
        return name[:-3] + "y"
    if name.endswith("s") and not name.endswith("ss") and len(name) > 3:
        return name[:-1]
    return name


def _primitive_name(node: dict) -> str | None:
    if set(node) == {"type"} and isinstance(node["type"], str):
        return node["type"]
    for spec, name in _PRIMITIVE_NAMES:
        if node == spec:
            return name
    return None


def _structural_name(node: dict, unique_ctxs: list[str], assigned: dict[str, str]) -> str | None:
    base = _primitive_name(node)
    if base is not None:
        return base
    if set(node) == {"anyOf"} and len(node["anyOf"]) == 2 and {"type": "null"} in node["anyOf"]:
        inner = next(branch for branch in node["anyOf"] if branch != {"type": "null"})
        inner_name = assigned.get(_canon(inner)) or _primitive_name(inner)
        if inner_name:
            return f"nullable_{inner_name}"
    if node.get("oneOf") == [
        {"type": "string", "minLength": 1},
        {
            "type": "object",
            "minProperties": 1,
            "additionalProperties": {"type": "string", "minLength": 1},
        },
    ]:
        return "localized_text"
    props = set(node.get("properties", ()))
    if {"exit_code", "timed_out"} <= props:
        return "error_details"
    if {"path", "sha256", "member"} <= props:
        return "evidence_reference"
    if props == {"median", "min", "max"}:
        return "statistics"
    if props == {"numerator", "denominator", "excluded"}:
        return "count_ratio"
    if props == {"value", "missing_reason", "evidence_refs"}:
        return f"{unique_ctxs[0]}_value" if len(unique_ctxs) == 1 else "measured_value"
    if node.get("type") == "array" and isinstance(node.get("items"), dict):
        inner = node["items"]
        inner_name = assigned.get(_canon(inner)) or _primitive_name(inner)
        if inner_name and (len(unique_ctxs) != 1 or inner_name == "evidence_reference"):
            return f"{inner_name}_list"
    return None


def _pick_def_name(
    node: dict, ctxs: list[str], assigned: dict[str, str], used_names: set[str]
) -> str:
    unique_ctxs = list(dict.fromkeys(ctx for ctx in ctxs if ctx))
    base = _structural_name(node, unique_ctxs, assigned)
    if base is None:
        if len(unique_ctxs) == 1:
            base = unique_ctxs[0]
        elif unique_ctxs:
            top, top_count = Counter(ctx for ctx in ctxs if ctx).most_common(1)[0]
            base = top if top_count >= 2 and top_count * 2 >= len(ctxs) else unique_ctxs[0]
        else:
            base = "definition"
    name = base
    suffix = 2
    while name in used_names:
        name = f"{base}_{suffix}"
        suffix += 1
    used_names.add(name)
    return name


def _count_uses(node: dict, hoisted: set[str], uses: Counter[str]) -> None:
    for _, _, child in _iter_children(node):
        child_key = _canon(child)
        if child_key in hoisted:
            uses[child_key] += 1
        else:
            _count_uses(child, hoisted, uses)


def _dedup_schema(root: dict) -> dict:
    """Hoist repeated sub-schemas into Draft 2020-12 $defs without altering semantics."""
    nodes_by_key: dict[str, dict] = {}
    contexts: defaultdict[str, list[str]] = defaultdict(list)
    order: list[str] = []

    def register(node: dict, prop_ctx: str | None = None, *, is_root: bool = False) -> None:
        key = _canon(node)
        if not is_root:
            if prop_ctx:
                contexts[key].append(prop_ctx)
            if key in nodes_by_key:
                return
            nodes_by_key[key] = node
            order.append(key)
        for kind, name, child in _iter_children(node):
            if kind == "prop":
                cleaned = _clean_ident(name)
                next_ctx = (
                    cleaned
                    if cleaned and not name.startswith("/")
                    else (_singularize(prop_ctx) if prop_ctx else "item")
                )
            elif name == "items" and prop_ctx:
                next_ctx = _singularize(prop_ctx)
            else:
                next_ctx = prop_ctx
            register(child, next_ctx)

    register(root, is_root=True)
    order_index = {key: idx for idx, key in enumerate(order)}

    indeg: Counter[str] = Counter()
    visited: set[str] = set()

    def count_edges(node: dict) -> None:
        for _, _, child in _iter_children(node):
            child_key = _canon(child)
            indeg[child_key] += 1
            if child_key not in visited:
                visited.add(child_key)
                count_edges(child)

    count_edges(root)
    hoisted = {key for key, degree in indeg.items() if degree >= 2}

    while hoisted:
        placeholders = {key: f"d{order_index[key]}" for key in hoisted}
        uses: Counter[str] = Counter()
        _count_uses(root, hoisted, uses)
        for key in hoisted:
            _count_uses(nodes_by_key[key], hoisted, uses)
        prunable = []
        for key in hoisted:
            lines = _rendered_lines(_rewrite_refs(nodes_by_key[key], placeholders, is_root=True))
            savings = (lines - 3) * uses[key] - lines
            if uses[key] < 2 or lines < _MIN_DEF_LINES or savings < _MIN_DEF_SAVINGS:
                prunable.append((savings, lines, order_index[key], key))
        if not prunable:
            break
        prunable.sort()
        hoisted.remove(prunable[0][3])

    if not hoisted:
        return root

    assigned: dict[str, str] = {}
    used_names: set[str] = set(root.get("$defs", ()))
    for key in sorted(hoisted, key=lambda item: (len(item), order_index[item])):
        assigned[key] = _pick_def_name(nodes_by_key[key], contexts[key], assigned, used_names)

    result = _rewrite_refs(root, assigned, is_root=True)
    defs = dict(result.get("$defs", {}))
    for key, name in sorted(assigned.items(), key=lambda item: item[1]):
        defs[name] = _rewrite_refs(nodes_by_key[key], assigned, is_root=True)
    result["$defs"] = defs
    return result


@cache
def schemas_for() -> dict[str, Mapping[str, JSONValue]]:
    """Return the unique current registry; legacy wire revisions need migration."""
    from inferyard.contracts.schemas_context_speed import CONTEXT_SPEED_RESULT
    from inferyard.contracts.schemas_engine_check import ENGINE_CHECK
    from inferyard.contracts.schemas_events import EVENT, SAMPLE, SELECTION
    from inferyard.contracts.schemas_experiment import (
        ANALYSIS,
        EXPERIMENT,
        METRIC_DEFINITION,
        METRIC_OBSERVATION,
        PLAN,
        RUN,
    )
    from inferyard.contracts.schemas_extensions import (
        CLOSED_CONCURRENCY,
        NATIVE_TOOLS,
        TOTAL_OBSERVER_CONTROL,
        TOTAL_TRIAL_CONTROL,
    )
    from inferyard.contracts.schemas_layout import INPUTS, OBSERVATION_RECORD, PREPARED_REQUEST
    from inferyard.contracts.schemas_local_engines import (
        INSTALLATION,
        LOCAL_CONFIG_INPUT,
        LOCAL_CONFIG_SCHEMA,
    )
    from inferyard.contracts.schemas_matrix import MATRIX_PLAN, MATRIX_SUMMARY
    from inferyard.contracts.schemas_memory_check import MEMORY_CHECK
    from inferyard.contracts.schemas_model_catalog import MODEL_CATALOG
    from inferyard.contracts.schemas_services import SERVE_PLAN, SERVICE_DISCOVERY
    from inferyard.contracts.schemas_storage import MANIFEST, SUMMARY
    from inferyard.contracts.schemas_studio_report import STUDIO_REPORT

    return {
        "context_speed_result": CONTEXT_SPEED_RESULT,
        "inputs": INPUTS,
        "observation_record": OBSERVATION_RECORD,
        "prepared_request": PREPARED_REQUEST,
        "config": {"oneOf": [CONFIG, LAB_CONFIG, LOCAL_CONFIG_SCHEMA]},
        "local_engine_installation": INSTALLATION,
        "memory_check": MEMORY_CHECK,
        "model_catalog": MODEL_CATALOG,
        "service_discovery": SERVICE_DISCOVERY,
        "engine_check": ENGINE_CHECK,
        "config_input": {"oneOf": [CONFIG_INPUT, LAB_CONFIG_INPUT, LOCAL_CONFIG_INPUT]},
        "bundle": BUNDLE,
        "score": SCORE,
        "event": EVENT,
        "sample": SAMPLE,
        "selection": SELECTION,
        "experiment": EXPERIMENT,
        "plan": PLAN,
        "run": RUN,
        "metric_definition": METRIC_DEFINITION,
        "metric_observation": METRIC_OBSERVATION,
        "analysis": ANALYSIS,
        "manifest": MANIFEST,
        "summary": SUMMARY,
        "serve_plan": _wire_spec(SERVE_PLAN),
        "matrix_plan": _wire_spec(MATRIX_PLAN),
        "matrix_summary": _wire_spec(MATRIX_SUMMARY),
        "studio_report": _wire_spec(STUDIO_REPORT),
        "closed_concurrency": _wire_spec(CLOSED_CONCURRENCY),
        "native_tools": _wire_spec(NATIVE_TOOLS),
        "total_observer_control": {
            "oneOf": [_wire_spec(TOTAL_OBSERVER_CONTROL), _wire_spec(TOTAL_TRIAL_CONTROL)]
        },
    }


@cache
def _exported_schema(kind):
    return _dedup_schema(
        {
            "$schema": "https://json-schema.org/draft/2020-12/schema",
            "$id": f"urn:local-ai-bench:schema:v{SCHEMA_VERSION}:{kind}",
            "title": f"InferYard {kind} v{SCHEMA_VERSION}",
            **deepcopy(schemas_for()[kind]),
        }
    )


def export_schema(kind):
    """Return a detached schema for the sole active wire revision."""
    return deepcopy(_exported_schema(kind))
