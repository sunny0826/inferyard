"""Load and normalize local configuration, without networking or probing a service."""

from __future__ import annotations

import hashlib
import os
import tomllib
from copy import deepcopy
from dataclasses import dataclass
from pathlib import Path, PureWindowsPath

from inferyard.contracts.endpoint import validate_endpoint
from inferyard.contracts.schemas import CONFIG_DEFAULTS
from inferyard.contracts.validation import Document, strict_json_loads, validate_document
from inferyard.errors import ContractError

MAX_DOCUMENT_BYTES = 16 * 1024 * 1024
PATH_FIELDS = (
    ("model", "local_path"),
    ("model", "template_path"),
    ("engine", "binary_path"),
    ("engine", "runtime_library_manifest"),
    ("bundle", "path"),
    ("output", "root"),
)
_LOCAL_PATH_FIELDS = (
    ("model", "local_path"),
    ("model", "template_path"),
    ("engine", "installation_path"),
    ("engine", "working_directory"),
    ("engine", "polystrata_config_path"),
    ("endpoint", "binding_path"),
    ("bundle", "path"),
    ("output", "root"),
)
_BUNDLE_DOC_CACHE: dict[tuple[int, int, int, int], tuple[str, Document]] = {}
_BUNDLE_SHA_CACHE: dict[bytes, tuple[str, Document]] = {}
_CONFIG_DOC_CACHE: dict[tuple[str, int, int, int, int], tuple[bytes, Document, str, str]] = {}


def put_lru(cache: dict, key, value, limit: int) -> None:
    cache.pop(key, None)
    cache[key] = value
    while len(cache) > limit:
        cache.pop(next(iter(cache)))


def file_stamp(target: Path) -> tuple[int, int, int, int] | None:
    try:
        st = target.stat()
        return (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
    except OSError:
        return None


def path_fields(config):
    from inferyard.contracts.engine_profiles import is_local

    fields = _LOCAL_PATH_FIELDS if is_local(config) else PATH_FIELDS
    return tuple((section, key) for section, key in fields if key in config.get(section, {}))


def read_document(path: Path) -> bytes:
    with path.open("rb") as stream:
        raw = stream.read(MAX_DOCUMENT_BYTES + 1)
    if len(raw) > MAX_DOCUMENT_BYTES:
        raise ContractError("document", "exceeds size limit")
    return raw


@dataclass(frozen=True, slots=True)
class LoadedConfig:
    source: Path | None
    config: Document
    bundle: Document
    source_data: bytes | None = None
    source_media_type: str | None = None
    source_missing_reason: str | None = None

    def configuration_source(self) -> dict:
        if self.source_data is not None:
            return {"media_type": self.source_media_type, "data": self.source_data, "missing_reason": None}
        if self.source_missing_reason is not None:
            return {"media_type": None, "data": None, "missing_reason": self.source_missing_reason}
        if self.source is not None:
            return {
                "media_type": "application/toml" if self.source.suffix == ".toml" else "application/json",
                "data": read_document(self.source),
                "missing_reason": None,
            }
        return {"media_type": None, "data": None, "missing_reason": "configuration_source_unavailable"}


def validate_runtime_config(config: dict) -> None:
    """Apply credential and capacity rules to TOML and frozen JSON alike."""
    from inferyard.contracts.local_environment import has_embedded_url_credentials
    from inferyard.evidence.formats import require_input

    require_input(config, "config")
    validate_document("config", config)
    validate_endpoint(config["endpoint"]["url"])
    for index, argument in enumerate(config["engine"]["startup_args"]):
        option, _, value = argument.partition("=")
        lowered = option.strip().lower()
        if (
            lowered in ("--api-key", "--api-key-file", "--password", "--token", "-hft", "--hf-token")
            or lowered.startswith("sk-")
            or value.strip().lower().startswith("sk-")
            or has_embedded_url_credentials(argument)
        ):
            raise ContractError(f"config.engine.startup_args[{index}]", "credential arguments are not allowed; use a reference")
    if config["generation"]["max_tokens"] > config["conditions"]["context_size"]:
        raise ContractError("config.generation.max_tokens", "exceeds total context size")


def normalize_config_dict(
    incoming: dict, base_dir: Path, *, apply_defaults: bool = True, skip_win_abs_on_windows: bool = False
) -> dict:
    from inferyard.evidence.formats import require_input

    normalized = deepcopy(incoming)
    if apply_defaults:
        require_input(normalized, "config")
        validate_document("config_input", normalized)
        for section, defaults in CONFIG_DEFAULTS.items():
            target = normalized.setdefault(section, {})
            for key, value in defaults.items():
                if key not in target:
                    target[key] = deepcopy(value)
    validate_runtime_config(normalized)
    is_lab = normalized["engine"]["adapter"] in ("kvmem", "ninfer")
    skip_win_abs = is_lab and (skip_win_abs_on_windows or os.name != "nt")
    for section, key in path_fields(normalized):
        if skip_win_abs and PureWindowsPath(normalized[section][key]).is_absolute():
            continue
        normalized[section][key] = str((base_dir / normalized[section][key]).resolve())
    if "component_ledger_path" in normalized["model"] and not is_lab:
        normalized["model"]["component_ledger_path"] = str((base_dir / normalized["model"]["component_ledger_path"]).resolve())
    for key in ("parameter_evidence", "service_evidence"):
        normalized["evidence"][key] = [str((base_dir / value).resolve()) for value in normalized["evidence"][key]]
    return normalized


def verify_rendered_config(path: str | Path, content: str, expected: dict) -> bool:
    """Verify rendered TOML normalizes identically to expected without re-parsing the bundle JSON."""
    source = Path(path).resolve()
    try:
        normalized = normalize_config_dict(tomllib.loads(content), source.parent)
    except (tomllib.TOMLDecodeError, UnicodeError, ContractError):
        return False
    if normalized != expected:
        return False
    if (st := file_stamp(source)) is not None:
        try:
            put_lru(
                _CONFIG_DOC_CACHE, (str(source), *st),
                (content.encode("utf-8"), Document.parse("config", normalized), normalized["bundle"]["path"], normalized["bundle"]["version"]),
                16,
            )
        except ContractError:
            pass
    return True


def _load_bundle_document(bundle_path: Path) -> tuple[str, Document]:
    from inferyard.bundles.registry import _RESOLVED_BUNDLE_CACHE
    from inferyard.evidence.formats import require_input

    st = bundle_path.stat()
    cache_key = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
    if (cached := _BUNDLE_DOC_CACHE.get(cache_key)) is not None:
        return cached
    bundle_raw = read_document(bundle_path)
    digest = hashlib.sha256(bundle_raw).digest()
    if (sha_cached := _BUNDLE_SHA_CACHE.get(digest)) is not None:
        version, doc = sha_cached
    elif (reg_doc := _RESOLVED_BUNDLE_CACHE.get(digest)) is not None:
        version, doc = str(reg_doc.to_dict()["version"]), reg_doc
        _BUNDLE_SHA_CACHE[digest] = (version, doc)
    else:
        try:
            bundle_data = strict_json_loads(bundle_raw.decode("utf-8"))
        except UnicodeError as exc:
            raise ContractError("bundle", "invalid UTF-8") from exc
        require_input(bundle_data, "bundle")
        doc, version = Document.parse("bundle", bundle_data), str(bundle_data["version"])
        put_lru(_BUNDLE_SHA_CACHE, digest, (version, doc), 16)
    if file_stamp(bundle_path) == cache_key:
        put_lru(_BUNDLE_DOC_CACHE, cache_key, (version, doc), 24)
    return version, doc


def cache_bundle_document(bundle_path: Path, version: str, doc: Document) -> None:
    if (cache_key := file_stamp(bundle_path)) is not None:
        put_lru(_BUNDLE_DOC_CACHE, cache_key, (version, doc), 24)
        put_lru(_BUNDLE_SHA_CACHE, hashlib.sha256(doc.to_bytes()).digest(), (version, doc), 16)


def bundle_document_for_sha(sha_hex: str) -> Document | None:
    from inferyard.bundles.registry import _RESOLVED_BUNDLE_CACHE

    try:
        digest = bytes.fromhex(sha_hex)
    except ValueError:
        return None
    if (hit := _BUNDLE_SHA_CACHE.get(digest)) is not None:
        return hit[1]
    return _RESOLVED_BUNDLE_CACHE.get(digest)


def load_local_bundle_cached(path: Path) -> tuple[Document, dict]:
    from inferyard.config.bundle import require_review
    from inferyard.provisioning.preparation_io import read_json as prep_read_json

    st = path.stat()
    if (cached := _BUNDLE_DOC_CACHE.get((st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns))) is not None:
        return cached[1], cached[1].to_dict()
    bundle_dict = prep_read_json(path)
    require_review(bundle_dict)
    doc = Document.parse("bundle", bundle_dict)
    cache_bundle_document(path, str(bundle_dict["version"]), doc)
    return doc, bundle_dict


def load_config(path: str | Path) -> LoadedConfig:
    source = Path(path).resolve()
    st = file_stamp(source)
    st_key = (str(source), *st) if st is not None else None
    if st_key is not None and (cached := _CONFIG_DOC_CACHE.get(st_key)) is not None:
        raw, config_doc, bundle_path_str, expected_bundle_ver = cached
        bundle_version, bundle = _load_bundle_document(Path(bundle_path_str))
        if bundle_version != expected_bundle_ver:
            raise ContractError("config.bundle.version", "does not match corpus version")
        return LoadedConfig(source, config_doc, bundle, raw, "application/toml")

    raw = read_document(source)
    try:
        incoming = tomllib.loads(raw.decode("utf-8"))
    except (tomllib.TOMLDecodeError, UnicodeError) as exc:
        raise ContractError("config", "invalid UTF-8 TOML syntax") from exc
    normalized = normalize_config_dict(incoming, source.parent)
    bundle_version, bundle = _load_bundle_document(Path(normalized["bundle"]["path"]))
    if bundle_version != normalized["bundle"]["version"]:
        raise ContractError("config.bundle.version", "does not match corpus version")
    config_doc = Document.parse("config", normalized)
    if st_key is not None and file_stamp(source) == st:
        put_lru(_CONFIG_DOC_CACHE, st_key, (raw, config_doc, normalized["bundle"]["path"], normalized["bundle"]["version"]), 16)
    return LoadedConfig(source, config_doc, bundle, raw, "application/toml")
