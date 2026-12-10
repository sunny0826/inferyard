"""Fetch, validate, and atomically cache remote catalog.bundle.json."""

from __future__ import annotations

import hashlib
import json
import os
import tempfile
import urllib.error
import urllib.request
from pathlib import Path
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

DEFAULT_CATALOG_BUNDLE_URL = "https://updates.guoxudong.io/catalog/v1/catalog.bundle.json"


def default_catalog_url() -> str:
    env_url = os.environ.get("INFERYARD_CATALOG_URL", "").strip()
    return env_url or DEFAULT_CATALOG_BUNDLE_URL


def _read_cached_meta_and_sha(meta_path: Path, bundle_path: Path) -> tuple[JSONRecord, str] | None:
    try:
        doc = json.loads(meta_path.read_text(encoding="utf-8"))
        actual_sha = hashlib.sha256(bundle_path.read_bytes()).hexdigest()
    except (OSError, ValueError):
        return None
    return (doc, actual_sha) if isinstance(doc, dict) else None


def _read_valid_cached_etag(
    meta_path: Path, bundle_path: Path, url: str, expected_sha256: str | None = None,
) -> str:
    loaded = _read_cached_meta_and_sha(meta_path, bundle_path)
    if loaded is None:
        return ""
    doc, actual_sha = loaded
    etag, sha = str(doc.get("etag") or ""), str(doc.get("sha256") or "")
    if doc.get("url") != url or not etag or actual_sha != sha:
        return ""
    if expected_sha256 and actual_sha != expected_sha256.lower():
        return ""
    return etag


def _write_atomic(dest: Path, data: bytes) -> None:
    dest.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f"{dest.name}.", suffix=".tmp", dir=str(dest.parent))
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
        tmp_path.replace(dest)
    except Exception:
        tmp_path.unlink(missing_ok=True)
        raise


def _fetch_remote_bundle(
    url: str, *, etag: str, proxy_origin: str | None, timeout: float, bundle_path: Path,
) -> tuple[bytes, str] | JSONRecord:
    headers = {"Accept": "application/json", "User-Agent": "InferYard-Catalog/1"}
    if etag:
        headers["If-None-Match"] = etag
    req = urllib.request.Request(url, headers=headers)
    handlers: list[urllib.request.BaseHandler] = []
    if proxy_origin:
        handlers.append(urllib.request.ProxyHandler({"http": proxy_origin, "https": proxy_origin}))
    try:
        with urllib.request.build_opener(*handlers).open(req, timeout=timeout) as resp:
            return resp.read(), str(resp.headers.get("ETag", ""))
    except urllib.error.HTTPError as exc:
        if exc.code == 304:
            if etag:
                return {"status": "not_modified", "etag": etag, "cache_path": str(bundle_path)}
            return {
                "status": "rejected",
                "error": "unexpected_304_without_valid_cache",
                "cache_path": str(bundle_path),
            }
        return {"status": "offline_fallback", "error": f"HTTP {exc.code}", "cache_path": str(bundle_path)}
    except (OSError, urllib.error.URLError) as exc:
        return {"status": "offline_fallback", "error": str(exc), "cache_path": str(bundle_path)}


def _validate_remote_bundle(
    raw: bytes, *, expected_sha256: str | None,
) -> tuple[str, JSONRecord] | JSONRecord:
    from inferyard.catalog.loader import _dict_items, validate_catalog

    actual_sha = hashlib.sha256(raw).hexdigest()
    if expected_sha256 and actual_sha != expected_sha256.lower():
        return {"status": "rejected", "error": "sha256_mismatch", "expected": expected_sha256, "actual": actual_sha}
    try:
        doc = json.loads(raw.decode("utf-8"))
    except ValueError as exc:
        return {"status": "rejected", "error": f"invalid_json: {exc}"}
    if not isinstance(doc, dict) or not isinstance(doc.get("catalog"), dict):
        return {"status": "rejected", "error": "missing_catalog_envelope"}
    raw_ev = doc.get("evidence")
    ev_map = {str(k): _dict_items(v) for k, v in raw_ev.items()} if isinstance(raw_ev, dict) else {}
    errors = validate_catalog(doc["catalog"], evidence_map=ev_map)
    if errors:
        return {"status": "rejected", "error": "validation_failed", "details": errors[:5]}
    return actual_sha, doc["catalog"]


def refresh_catalog(
    url: str | None = None, *, cache_dir: Path | None = None, proxy_origin: str | None = None,
    expected_sha256: str | None = None, timeout: float = 15.0,
) -> JSONRecord:
    """Fetch a remote catalog.bundle.json with ETag, validate schema & SHA-256, and cache atomically."""
    from inferyard.catalog.loader import (
        _CACHE_BUNDLE_NAME,
        _CACHE_META_NAME,
        _cache_dir,
        _dict_items,
        clear_catalog_cache,
    )

    target_url = (url or "").strip() or default_catalog_url()
    root = _cache_dir(cache_dir)
    meta_path, bundle_path = root / _CACHE_META_NAME, root / _CACHE_BUNDLE_NAME
    etag = _read_valid_cached_etag(meta_path, bundle_path, target_url, expected_sha256=expected_sha256)
    fetched = _fetch_remote_bundle(
        target_url, etag=etag, proxy_origin=proxy_origin, timeout=timeout, bundle_path=bundle_path,
    )
    if isinstance(fetched, dict):
        return fetched
    raw, new_etag = fetched
    validated = _validate_remote_bundle(raw, expected_sha256=expected_sha256)
    if isinstance(validated, dict):
        return validated
    actual_sha, catalog_doc = validated
    _write_atomic(bundle_path, raw)
    _write_atomic(
        meta_path,
        json.dumps({"etag": new_etag, "sha256": actual_sha, "url": target_url}, indent=2).encode("utf-8"),
    )
    clear_catalog_cache()
    return {
        "status": "updated", "etag": new_etag, "sha256": actual_sha, "url": target_url,
        "cache_path": str(bundle_path), "family_count": len(_dict_items(catalog_doc.get("models"))),
    }
