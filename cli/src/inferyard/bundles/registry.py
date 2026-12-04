"""Discover, load, and verify benchmark bundles from packaged or repo benchmarks/."""

from __future__ import annotations

import hashlib
import re
from importlib.resources import files
from pathlib import Path, PurePosixPath

from inferyard.contracts.bundle import content_hash, validate_bundle
from inferyard.contracts.context_speed_profile import (
    BUNDLE_CONTENT_SHA256 as CONTEXT_SPEED_CONTENT_SHA256,
    BUNDLE_ID as CONTEXT_SPEED_BUNDLE_ID,
    BUNDLE_VERSION as CONTEXT_SPEED_BUNDLE_VERSION,
    CASES as CONTEXT_SPEED_CASES,
    PROFILE as CONTEXT_SPEED_PROFILE,
)
from inferyard.contracts.schemas_tasks import EXECUTION_HINTS
from inferyard.contracts.validation import Document, strict_json_loads, validate_value
from inferyard.errors import ContractError
from inferyard.provisioning.preparation_io import PreparationError

_VALID_NAME = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$")
_CONTEXT_SPEED_CASE_IDS = frozenset(CONTEXT_SPEED_CASES.values())
_CATALOG_CACHE: tuple[bytes, dict] | None = None
_RESOURCE_FILE_CACHE: dict[tuple[int, int, int, int], bytes] = {}
_RESOLVED_BUNDLE_CACHE: dict[bytes, Document] = {}
_BUNDLE_ID_ENTRY_CACHE: dict[str, dict | None] = {}


def _safe_rel_path(name: str) -> PurePosixPath:
    if not isinstance(name, str) or not name or "\\" in name or "\x00" in name:
        raise PreparationError("package_resource_invalid", 4)
    rel = PurePosixPath(name)
    if (
        rel.is_absolute()
        or not rel.parts
        or any(part in ("", ".", "..") or ":" in part for part in rel.parts)
        or rel.as_posix() != name
    ):
        raise PreparationError("package_resource_invalid", 4)
    return rel


def _benchmarks_root():
    packaged = files("inferyard").joinpath("data/benchmarks")
    try:
        if packaged.joinpath("catalog.json").is_file():
            return packaged
    except (OSError, ValueError):
        pass
    # Editable checkout fallback: <repo>/cli/src/inferyard/bundles/registry.py -> <repo>/benchmarks
    for parent in Path(__file__).resolve().parents:
        candidate = parent / "benchmarks"
        if (candidate / "catalog.json").is_file():
            return candidate
    raise PreparationError("package_resource_invalid", 4)


def _read_resource_bytes(rel_path: str) -> bytes:
    rel = _safe_rel_path(rel_path)
    root = _benchmarks_root()
    try:
        target = root.joinpath(*rel.parts)
        if isinstance(target, Path):
            st = target.stat()
            st_key = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
            cached = _RESOURCE_FILE_CACHE.get(st_key)
            if cached is not None:
                return cached
            raw = target.read_bytes()
            _RESOURCE_FILE_CACHE[st_key] = raw
            while len(_RESOURCE_FILE_CACHE) > 24:
                _RESOURCE_FILE_CACHE.pop(next(iter(_RESOURCE_FILE_CACHE)))
            return raw
        return target.read_bytes()
    except (OSError, ValueError):
        raise PreparationError("package_resource_invalid", 4) from None


def catalog() -> dict:
    global _CATALOG_CACHE
    raw = _read_resource_bytes("catalog.json")
    if _CATALOG_CACHE is not None and _CATALOG_CACHE[0] == raw:
        return _CATALOG_CACHE[1]
    try:
        doc = strict_json_loads(raw.decode("utf-8"))
    except (UnicodeError, ContractError) as exc:
        raise PreparationError("package_resource_invalid", 4) from exc
    if type(doc) is not dict or doc.get("schema_version") != 1:
        raise PreparationError("package_resource_invalid", 4)
    entries = doc.get("bundles")
    if type(entries) is not list or not entries:
        raise PreparationError("package_resource_invalid", 4)
    seen = set()
    for item in entries:
        if type(item) is not dict:
            raise PreparationError("package_resource_invalid", 4)
        name = item.get("name")
        rel = item.get("file")
        if (
            not isinstance(name, str)
            or not _VALID_NAME.fullmatch(name)
            or name in seen
            or not isinstance(rel, str)
        ):
            raise PreparationError("package_resource_invalid", 4)
        rel_path = _safe_rel_path(rel)
        if (
            len(rel_path.parts) != 2
            or rel_path.parts[0] != "bundles"
            or not rel_path.parts[1].endswith(".json")
        ):
            raise PreparationError("package_resource_invalid", 4)
        if "execution_hints" in item:
            try:
                validate_value(item["execution_hints"], EXECUTION_HINTS, "catalog.execution_hints")
            except ContractError as exc:
                raise PreparationError("package_resource_invalid", 4) from exc
        seen.add(name)
    _CATALOG_CACHE = (raw, doc)
    return doc


def catalog_entries() -> tuple[dict, ...]:
    return tuple(catalog()["bundles"])


def bundle_names() -> tuple[str, ...]:
    return tuple(entry["name"] for entry in catalog_entries())


def default_bundles() -> tuple[str, ...]:
    defaults = tuple(entry["name"] for entry in catalog_entries() if entry.get("default") is True)
    return defaults or bundle_names()[:1]


def catalog_entry(name_or_id: str) -> dict | None:
    for entry in catalog_entries():
        if entry["name"] == name_or_id:
            return entry
    if name_or_id in _BUNDLE_ID_ENTRY_CACHE:
        return _BUNDLE_ID_ENTRY_CACHE[name_or_id]
    # Fallback match by alias / bundle_id inside registered bundles.
    for entry in catalog_entries():
        try:
            raw = _read_resource_bytes(entry["file"])
            doc = _parse_bundle_doc_cached(raw, "package_resource_invalid", 4).to_dict()
        except (PreparationError, UnicodeError, ContractError):
            continue
        if type(doc) is dict and doc.get("bundle_id") == name_or_id:
            _BUNDLE_ID_ENTRY_CACHE[name_or_id] = entry
            return entry
    _BUNDLE_ID_ENTRY_CACHE[name_or_id] = None
    return None


def bundle_bytes(name: str) -> bytes:
    if not isinstance(name, str) or not _VALID_NAME.fullmatch(name):
        raise PreparationError("package_resource_invalid", 4)
    for entry in catalog_entries():
        if entry["name"] == name:
            return _read_resource_bytes(entry["file"])
    raise PreparationError("package_resource_invalid", 4)


def _derive_local_name(path: Path, bundle: dict) -> str:
    stem = path.stem
    if _VALID_NAME.fullmatch(stem):
        return stem
    bundle_id = bundle.get("bundle_id")
    if isinstance(bundle_id, str) and _VALID_NAME.fullmatch(bundle_id):
        return bundle_id
    raise PreparationError("invalid_input")


def _parse_bundle_doc_cached(raw: bytes, error_reason: str, error_code: int = 2) -> Document:
    digest = hashlib.sha256(raw).digest()
    cached = _RESOLVED_BUNDLE_CACHE.get(digest)
    if cached is not None:
        return cached
    try:
        doc = strict_json_loads(raw.decode("utf-8"))
        validate_bundle(doc)
        wrapped = Document.parse("bundle", doc)
    except (UnicodeError, ContractError, ValueError) as exc:
        raise PreparationError(error_reason, error_code) from exc
    _RESOLVED_BUNDLE_CACHE.pop(digest, None)
    _RESOLVED_BUNDLE_CACHE[digest] = wrapped
    while len(_RESOLVED_BUNDLE_CACHE) > 16:
        _RESOLVED_BUNDLE_CACHE.pop(next(iter(_RESOLVED_BUNDLE_CACHE)))
    return wrapped


def _parse_bundle_cached(raw: bytes, error_reason: str, error_code: int = 2) -> dict:
    return _parse_bundle_doc_cached(raw, error_reason, error_code).to_dict()


def resolve_bundle_spec_document(spec: str) -> tuple[str, bytes, Document, dict]:
    """Resolve a registered benchmark name or local bundle path with cached Document."""
    if not isinstance(spec, str) or not spec.strip():
        raise PreparationError("invalid_input")
    if spec in bundle_names():
        raw = bundle_bytes(spec)
        wrapped = _parse_bundle_doc_cached(raw, "package_resource_invalid", 4)
        return spec, raw, wrapped, wrapped.to_dict()

    path = Path(spec).expanduser()
    try:
        resolved = path.resolve(strict=True)
    except OSError:
        raise PreparationError("invalid_input") from None
    if not resolved.is_file():
        raise PreparationError("invalid_input")
    try:
        raw = resolved.read_bytes()
    except OSError as exc:
        raise PreparationError("invalid_input") from exc
    wrapped = _parse_bundle_doc_cached(raw, "invalid_input", 2)
    doc = wrapped.to_dict()
    return _derive_local_name(resolved, doc), raw, wrapped, doc


def resolve_bundle_spec(spec: str) -> tuple[str, bytes, dict]:
    """Resolve either a registered benchmark name or a local bundle JSON path."""
    name, raw, _, doc = resolve_bundle_spec_document(spec)
    return name, raw, doc


def _matching_catalog_entry(bundle: dict, name: str | None = None) -> dict | None:
    bundle_id = bundle.get("bundle_id") if isinstance(bundle, dict) else None
    if isinstance(bundle_id, str):
        return catalog_entry(bundle_id)
    if isinstance(name, str):
        return catalog_entry(name)
    return None


def effective_execution_hints(bundle: dict, name: str | None = None) -> dict:
    hints: dict = {}
    entry = _matching_catalog_entry(bundle, name)
    if entry and isinstance(entry.get("execution_hints"), dict):
        hints.update(entry["execution_hints"])
    inline = bundle.get("execution_hints") if isinstance(bundle, dict) else None
    if isinstance(inline, dict):
        hints.update(inline)
    return hints


def effective_metadata(bundle: dict, name: str | None = None) -> dict:
    meta: dict = {}
    entry = _matching_catalog_entry(bundle, name)
    if entry:
        for key in ("display_name", "description", "tags"):
            if key in entry:
                meta[key] = entry[key]
    inline = bundle.get("metadata") if isinstance(bundle, dict) else None
    if isinstance(inline, dict):
        meta.update(inline)
    return meta


def is_context_speed_bundle(bundle: dict, name: str | None = None) -> bool:
    if effective_execution_hints(bundle, name).get("profile") == CONTEXT_SPEED_PROFILE:
        return True
    if not isinstance(bundle, dict):
        return False
    cases = bundle.get("cases")
    if isinstance(cases, list) and any(
        isinstance(case, dict) and case.get("case_id") in _CONTEXT_SPEED_CASE_IDS
        for case in cases
    ):
        return True
    return False


def _verify_one(
    name: str,
    raw: bytes,
    source: str,
    entry: dict | None = None,
    *,
    doc: dict | None = None,
) -> dict:
    if doc is None:
        try:
            doc = strict_json_loads(raw.decode("utf-8"))
        except (UnicodeError, ContractError) as exc:
            raise ContractError(f"bundle.{name}", f"invalid JSON: {exc}") from exc
        validate_bundle(doc)
    cases = doc["cases"]
    categories = sorted({case["category"] for case in cases})
    meta = effective_metadata(doc, name)
    hints = effective_execution_hints(doc, name)
    digest = content_hash(doc)
    if hints.get("profile") == CONTEXT_SPEED_PROFILE:
        if (
            doc["task_protocol"] != "performance"
            or doc["bundle_id"] != CONTEXT_SPEED_BUNDLE_ID
            or doc["version"] != CONTEXT_SPEED_BUNDLE_VERSION
            or digest != CONTEXT_SPEED_CONTENT_SHA256
        ):
            raise ContractError(
                f"bundle.{name}.execution_hints.profile",
                "context-speed.v1 profile requires the frozen zh-context-speed bundle identity",
            )
    return {
        "name": name,
        "bundle_id": doc["bundle_id"],
        "version": doc["version"],
        "language": doc["language"],
        "task_protocol": doc["task_protocol"],
        "case_count": len(cases),
        "categories": categories,
        "default": bool(entry.get("default")) if entry else False,
        "display_name": meta.get("display_name"),
        "description": meta.get("description"),
        "tags": meta.get("tags", []),
        "execution_hints": hints,
        "content_sha256": digest,
        "file_sha256": hashlib.sha256(raw).hexdigest(),
        "source": source,
    }


def list_bundles() -> dict:
    items = []
    for entry in catalog_entries():
        raw = _read_resource_bytes(entry["file"])
        items.append(_verify_one(entry["name"], raw, entry["file"], entry))
    return {
        "schema_version": 1,
        "default_bundles": list(default_bundles()),
        "items": items,
    }


def _verify_local_bundle(path: Path) -> dict:
    raw = path.read_bytes()
    try:
        doc = strict_json_loads(raw.decode("utf-8"))
    except (UnicodeError, ContractError) as exc:
        raise ContractError(f"bundle.{path.stem}", f"invalid JSON: {exc}") from exc
    validate_bundle(doc)
    return _verify_one(_derive_local_name(path, doc), raw, str(path), doc=doc)


def verify_bundles(target: Path | None = None) -> dict:
    if target is not None:
        resolved = target.expanduser().resolve(strict=True)
        if resolved.is_file():
            return {"verified": True, "items": [_verify_local_bundle(resolved)]}
        if resolved.is_dir():
            files_found = sorted(resolved.glob("*.json"))
            if not files_found:
                raise ContractError("bundles.verify", "no bundle JSON files found")
            return {"verified": True, "items": [_verify_local_bundle(p) for p in files_found]}
        raise ContractError("bundles.verify", "target must be a file or directory")

    entries = catalog_entries()
    items = []
    registered_files = set()
    for entry in entries:
        registered_files.add(entry["file"])
        raw = _read_resource_bytes(entry["file"])
        items.append(_verify_one(entry["name"], raw, entry["file"], entry))

    # When running against a filesystem benchmarks/ directory, ensure no unregistered bundle JSONs.
    root = _benchmarks_root()
    if isinstance(root, Path):
        bundles_dir = root / "bundles"
        if bundles_dir.is_dir():
            on_disk = {f"bundles/{p.name}" for p in bundles_dir.glob("*.json")}
            unregistered = sorted(on_disk - registered_files)
            if unregistered:
                raise ContractError(
                    "bundles.catalog",
                    f"unregistered bundle files in benchmarks/bundles: {', '.join(unregistered)}",
                )
    return {"verified": True, "default_bundles": list(default_bundles()), "items": items}
