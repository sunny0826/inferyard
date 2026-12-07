"""Public API for the sole active data contract with lazy validation/schema exports."""

from __future__ import annotations

from inferyard.errors import ContractError

TYPE_CHECKING = False
if TYPE_CHECKING:
    from inferyard.contracts.validation import (
        Document, ExecutionState, QualityState, strict_json_loads, validate_document,
    )

_VALIDATION_EXPORTS = frozenset({
    "Document", "ExecutionState", "QualityState", "strict_json_loads", "validate_document",
})

__all__ = [
    "ContractError", "Document", "ExecutionState", "QualityState", "strict_json_loads",
    "validate_document",
]


def __getattr__(name: str):
    if name in _VALIDATION_EXPORTS:
        from inferyard.contracts import validation

        return getattr(validation, name)
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")
