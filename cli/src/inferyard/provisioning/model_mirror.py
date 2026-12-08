"""ModelScope mirror URL derivation, probing, and runtime-asset equivalence checks."""

from __future__ import annotations

from pathlib import Path
from urllib.parse import quote

import httpx

from inferyard.contracts.json_digest import JSONRecord, JSONValue
from inferyard.provisioning import model_resolve
from inferyard.provisioning.preparation_io import PreparationError

__all__ = [
    "build_modelscope_mirror_url",
    "mirror_sizes_compatible",
    "probe_modelscope_mirror",
    "resolved_kind",
    "verify_mirror_equivalence",
]

_DIR_MIRROR_TOLERANCE_BYTES = 1 << 20  # Fallback tolerance when directory_assets is absent


def resolved_kind(resolved: JSONRecord) -> str:
    """Infer normalized artifact kind ('directory', 'gguf', or 'ninfer') from a resolve payload."""
    raw = str(resolved.get("kind") or "").strip().lower()
    if raw in ("directory", "gguf", "ninfer"):
        return raw
    path = str(resolved.get("path") or "").lower()
    if path.endswith(".ninfer"):
        return "ninfer"
    return "gguf" if path.endswith(".gguf") else "directory"


def _positive_int(value: JSONValue) -> int | None:
    if isinstance(value, int) and not isinstance(value, bool) and value > 0:
        return value
    return None


def mirror_sizes_compatible(kind: str, primary_bytes: int | None, mirror_bytes: int | None) -> bool:
    """Verify primary and mirror byte sizes are both known and match."""
    primary = _positive_int(primary_bytes)
    mirror = _positive_int(mirror_bytes)
    if primary is None or mirror is None:
        return False
    if kind == "directory":
        tolerance = max(_DIR_MIRROR_TOLERANCE_BYTES, int(primary * 0.001))
        return abs(mirror - primary) <= tolerance
    return mirror == primary


def build_modelscope_mirror_url(resolved: JSONRecord) -> str | None:
    """Build the same-repo ModelScope mirror candidate URL for a resolved HuggingFace source."""
    if str(resolved.get("platform") or "") != "huggingface":
        return None
    repo = str(resolved.get("repository") or "").strip("/")
    if not repo or "/" not in repo:
        return None
    kind = resolved_kind(resolved)
    rel_path = str(resolved.get("path") or "").strip("/")
    if kind == "directory":
        suffix = f"/tree/master/{quote(rel_path, safe='/')}" if rel_path else ""
        return f"https://modelscope.cn/models/{repo}{suffix}"
    if not rel_path:
        return None
    return f"https://modelscope.cn/models/{repo}/resolve/master/{quote(rel_path, safe='/')}"


def _non_negative_int(value: JSONValue) -> int | None:
    if isinstance(value, int) and not isinstance(value, bool) and value >= 0:
        return value
    return None


def _asset_size_map(value: JSONValue) -> dict[str, int] | None:
    if not isinstance(value, dict) or not value:
        return None
    parsed: dict[str, int] = {}
    for key, raw_sz in value.items():
        sz = _non_negative_int(raw_sz)
        if not isinstance(key, str) or sz is None:
            return None
        parsed[key] = sz
    return parsed


def _has_required_directory_assets(assets: dict[str, int]) -> bool:
    names = {rel.lower() for rel in assets}
    has_config = "config.json" in names
    has_tok = any(
        n in ("tokenizer.json", "tokenizer.model", "tokenizer_config.json") or n.endswith("/tokenizer.json")
        for n in names
    )
    has_weights = any(
        n.endswith(".safetensors") or (Path(n).name.startswith("pytorch_model") and n.endswith(".bin"))
        for n in names
    )
    return has_config and has_tok and has_weights


def _verify_directory_assets(
    resolved: JSONRecord, mirror: JSONRecord, checked_url: str,
) -> JSONRecord | None:
    primary_assets = _asset_size_map(resolved.get("directory_assets"))
    mirror_assets = _asset_size_map(mirror.get("directory_assets"))
    if primary_assets is None or mirror_assets is None:
        return {"status": "assets_unverified", "checked_url": checked_url}
    if not _has_required_directory_assets(mirror_assets):
        return {"status": "assets_mismatch", "checked_url": checked_url, "reason": "incomplete_model_directory"}
    mismatched = sorted(rel for rel, sz in primary_assets.items() if mirror_assets.get(rel) != sz)
    if mismatched:
        return {"status": "assets_mismatch", "checked_url": checked_url, "mismatched_assets": mismatched[:10]}
    return None


def verify_mirror_equivalence(
    resolved: JSONRecord, mirror: JSONRecord, *, checked_url: str,
) -> JSONRecord | None:
    """Verify that a mirror matches the primary source's kind and runtime file sizes."""
    kind = resolved_kind(resolved)
    if resolved_kind(mirror) != kind:
        return {"status": "kind_mismatch", "checked_url": checked_url}
    if kind == "directory" and ("directory_assets" in resolved or "directory_assets" in mirror):
        return _verify_directory_assets(resolved, mirror, checked_url)
    primary_bytes = _positive_int(resolved.get("bytes"))
    mirror_bytes = _positive_int(mirror.get("bytes"))
    if primary_bytes is None or mirror_bytes is None:
        return {
            "status": "size_unverified",
            "checked_url": checked_url,
            "primary_bytes": resolved.get("bytes"),
            "mirror_bytes": mirror.get("bytes"),
        }
    if not mirror_sizes_compatible(kind, primary_bytes, mirror_bytes):
        return {
            "status": "size_mismatch",
            "checked_url": checked_url,
            "primary_bytes": primary_bytes,
            "mirror_bytes": mirror_bytes,
        }
    return None


def probe_modelscope_mirror(
    resolved: JSONRecord,
    *,
    timeout_seconds: int | float = 30,
    proxy_origin: str | None = None,
    client: httpx.Client | None = None,
) -> tuple[JSONRecord | None, JSONRecord]:
    """Probe the canonical same-repo ModelScope mirror for a resolved HuggingFace model."""
    if str(resolved.get("platform") or "") != "huggingface":
        return None, {"status": "skipped", "reason": "primary_not_huggingface"}
    candidate_url = build_modelscope_mirror_url(resolved)
    if candidate_url is None:
        return None, {"status": "skipped", "reason": "unmappable_source"}
    kind = resolved_kind(resolved)
    try:
        mirror = model_resolve.resolve_model_url(
            candidate_url,
            kind=kind,
            token_env=None,
            timeout_seconds=timeout_seconds,
            proxy_origin=proxy_origin,
            client=client,
        )
    except PreparationError as exc:
        cause = str(exc.details.get("failure_cause") or "") if isinstance(exc.details, dict) else ""
        return None, {
            "status": "not_found" if cause == "not_found" else "probe_failed",
            "checked_url": candidate_url,
            "reason": exc.reason,
            "details": exc.details,
        }
    if mismatch := verify_mirror_equivalence(resolved, mirror, checked_url=candidate_url):
        return None, mismatch
    return mirror, {
        "status": "matched",
        "checked_url": candidate_url,
        "pinned_url": mirror["pinned_url"],
    }
