"""Pure corpus structure, semantics and content hashing."""

from __future__ import annotations

import math
import re

from jsonschema import Draft202012Validator
from jsonschema.exceptions import SchemaError

from inferyard.contracts.json_digest import JSONRecord, digest, require_contract
from inferyard.contracts.schemas_tasks import BUNDLE, CASE
from inferyard.contracts.validation import bundle_invariants, json_bytes, validate_value
from inferyard.errors import ContractError

DEFAULT_BUNDLES = ("zh-core", "zh-svg-pelican")
_STRUCTURED_RULE_CACHE: dict[tuple[bytes, bytes], None] = {}
_POINTER_RE = re.compile(r"(?:/(?:[^~/]|~[01])*)*")
_INDEX_RE = re.compile(r"0|[1-9][0-9]*")


def content_hash(bundle):
    return digest({k: v for k, v in bundle.items() if k != "review_records"}, newline=False)


def pointer(value, path):
    """Resolve RFC6901 paths without permissive array indices or fallback values."""
    require_contract(_POINTER_RE.fullmatch(path) is not None, "case.rules.fields", "invalid JSON pointer")
    current = value
    for part in path.split("/")[1:]:
        key = part.replace("~1", "/").replace("~0", "~")
        if type(current) is dict:
            current = current[key]
        elif type(current) is list and _INDEX_RE.fullmatch(key):
            current = current[int(key)]
        else:
            raise KeyError(path)
    return current


def _json_tree(value, *, schema=False, depth=0):
    require_contract(depth <= 64, "case.rules", "nesting limit exceeded")
    if type(value) is dict:
        for k, child in value.items():
            require_contract(type(k) is str, "case.rules", "JSON object requires string keys")
            require_contract(not (schema and k in ("$ref", "$dynamicRef", "$recursiveRef")), "case.rules.json_schema", "references are not supported")
            _json_tree(child, schema=schema, depth=depth + 1)
    elif type(value) is list:
        for child in value:
            _json_tree(child, schema=schema, depth=depth + 1)
    elif type(value) is float:
        require_contract(math.isfinite(value), "case.rules", "non-finite JSON value")
    elif value is not None and type(value) not in (str, int, bool):
        raise ContractError("case.rules", "non-JSON value")


def validate_case(case):
    validate_value(case, CASE, "case")
    _validate_case_semantics(case)


def _validate_structured_rules(rules: JSONRecord) -> None:
    _json_tree(rules["json_schema"], schema=True)
    _json_tree(rules["expected"])
    rule_key = (json_bytes(rules["json_schema"]), json_bytes(rules["expected"]))
    if rule_key not in _STRUCTURED_RULE_CACHE:
        try:
            Draft202012Validator.check_schema(rules["json_schema"])
        except SchemaError as exc:
            raise ContractError("case.rules.json_schema", "invalid JSON Schema") from exc
        require_contract(Draft202012Validator(rules["json_schema"]).is_valid(rules["expected"]), "case.rules.expected", "reference violates schema")
        _STRUCTURED_RULE_CACHE[rule_key] = None
        while len(_STRUCTURED_RULE_CACHE) > 256:
            _STRUCTURED_RULE_CACHE.pop(next(iter(_STRUCTURED_RULE_CACHE)))
    fields = rules["fields"]
    require_contract(len(fields) == len(set(fields)), "case.rules.fields", "duplicate scored path")
    for path in fields:
        try:
            pointer(rules["expected"], path)
        except (KeyError, IndexError) as exc:
            raise ContractError("case.rules.fields", "reference path absent") from exc
        require_contract(not any(other != path and other.startswith(path + "/") for other in fields), "case.rules.fields", "overlapping scored paths")


def _validate_case_semantics(case: JSONRecord) -> None:
    cat, rules = case["category"], case["rules"]
    if cat == "svg":
        return
    if cat in ("instruction", "extraction"):
        bundle_invariants({"cases": [case]})
    elif cat == "math":
        aliases = rules.get("unit_aliases") or []
        require_contract(len(set(aliases)) == len(aliases), "case.rules.unit_aliases", "duplicate unit alias")
        require_contract(all(u == u.strip() for u in aliases), "case.rules.unit_aliases", "unit aliases must not have edge whitespace")
    elif cat == "classification":
        labels = rules["labels"]
        require_contract(len(set(labels)) == len(labels) and rules["expected"] in labels, "case.rules.labels", "duplicate label or unknown reference")
        require_contract(all(lbl == lbl.strip() for lbl in labels), "case.rules.labels", "labels must not have edge whitespace")
    elif cat == "structured":
        _validate_structured_rules(rules)


def validate_bundle(bundle: JSONRecord) -> list[str]:
    validate_value(bundle, BUNDLE, "bundle")
    return validate_bundle_semantics(bundle)


def validate_bundle_semantics(bundle: JSONRecord) -> list[str]:
    seen: set[str] = set()
    for case in bundle["cases"]:
        _validate_case_semantics(case)
        require_contract(case["case_id"] not in seen, "bundle.cases", "duplicate case_id")
        seen.add(case["case_id"])
        require_contract((case["category"] == "performance") == (bundle["task_protocol"] == "performance"), "bundle.task_protocol", "mixed quality and performance tasks")
    return []
