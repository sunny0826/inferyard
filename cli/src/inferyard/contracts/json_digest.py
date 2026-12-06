"""Stable SHA-256 over canonical JSON and shared contract validation predicates."""

import hashlib
import math

from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError

HEX_DIGITS = frozenset("0123456789abcdef")


def digest(value, *, newline: bool = True) -> str:
    raw = json_bytes(value)
    return hashlib.sha256(raw if newline else raw[:-1]).hexdigest()


def is_hex(value, length: int = 64) -> bool:
    return type(value) is str and len(value) == length and all(c in HEX_DIGITS for c in value)


def is_finite(value) -> bool:
    try:
        return type(value) in (int, float) and math.isfinite(value)
    except OverflowError:
        return False


def is_nonneg_int(value, *, maximum: int | None = None) -> bool:
    return type(value) is int and value >= 0 and (maximum is None or value <= maximum)


def require_contract(condition, path: str, reason: str) -> None:
    if not condition:
        raise ContractError(path, reason)


def check_contracts(checks, default_path: str | None = None) -> None:
    for item in checks:
        if len(item) == 2:
            cond, reason = item
            path = default_path
        else:
            cond, path, reason = item
        if not cond:
            raise ContractError(path, reason)
