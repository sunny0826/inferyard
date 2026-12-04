"""Load and normalize local configuration, without networking or probing a service."""

from __future__ import annotations

import hashlib
import tomllib
from copy import deepcopy
from dataclasses import dataclass
from pathlib import Path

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


def path_fields(config):
    from inferyard.contracts.engine_profiles import is_local

    if not is_local(config):
        return tuple(
            (section, key) for section, key in PATH_FIELDS if key in config.get(section, {})
        )
    return tuple(
        (section, key)
        for section, key in (
            ("model", "local_path"),
            ("model", "template_path"),
            ("engine", "installation_path"),
            ("engine", "working_directory"),
            ("engine", "polystrata_config_path"),
            ("endpoint", "binding_path"),
            ("bundle", "path"),
            ("output", "root"),
        )
        if key in config[section]
    )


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
            return {
                "media_type": self.source_media_type,
                "data": self.source_data,
                "missing_reason": None,
            }
        if self.source_missing_reason is not None:
            return {"media_type": None, "data": None, "missing_reason": self.source_missing_reason}
        if self.source is not None:
            return {
                "media_type": "application/toml"
                if self.source.suffix == ".toml"
                else "application/json",
                "data": read_document(self.source),
                "missing_reason": None,
            }
        return {
            "media_type": None,
            "data": None,
            "missing_reason": self.source_missing_reason or "configuration_source_unavailable",
        }


def validate_runtime_config(config: dict) -> None:
    """Apply credential and capacity rules to TOML and frozen JSON alike."""
    from inferyard.evidence.formats import require_input

    require_input(config, "config")
    validate_document("config", config)
    validate_endpoint(config["endpoint"]["url"])
    from inferyard.contracts.local_environment import has_embedded_url_credentials

    for index, argument in enumerate(config["engine"]["startup_args"]):
        option, _, value = argument.partition("=")
        lowered = option.strip().lower()
        if (
            lowered in ("--api-key", "--api-key-file", "--password", "--token", "-hft", "--hf-token")
            or lowered.startswith("sk-")
            or value.strip().lower().startswith("sk-")
            or has_embedded_url_credentials(argument)
        ):
            raise ContractError(
                f"config.engine.startup_args[{index}]",
                "credential arguments are not allowed; use a reference",
            )
    if config["generation"]["max_tokens"] > config["conditions"]["context_size"]:
        raise ContractError("config.generation.max_tokens", "exceeds total context size")


_BUNDLE_DOC_CACHE: dict[tuple[int, int, int, int], tuple[str, Document]] = {}
_BUNDLE_SHA_CACHE: dict[bytes, tuple[str, Document]] = {}
_CONFIG_DOC_CACHE: dict[tuple[str, int, int, int, int], tuple[bytes, Document, str, str]] = {}


def _normalize_parsed_config(incoming: dict, source: Path) -> dict:
    from inferyard.evidence.formats import require_input

    require_input(incoming, "config")
    validate_document("config_input", incoming)
    normalized = deepcopy(incoming)
    for section, defaults in CONFIG_DEFAULTS.items():
        target = normalized.setdefault(section, {})
        for key, value in defaults.items():
            if key not in target:
                target[key] = deepcopy(value)
    validate_runtime_config(normalized)
    if normalized["engine"]["adapter"] in ("kvmem", "ninfer"):
        import os
        from pathlib import PureWindowsPath

        if os.name != "nt":
            paths = [
                (section, key)
                for section, key in path_fields(normalized)
                if not PureWindowsPath(normalized[section][key]).is_absolute()
            ]
        else:
            paths = path_fields(normalized)
    else:
        paths = path_fields(normalized)
    for section, key in paths:
        value = Path(normalized[section][key])
        normalized[section][key] = str((source.parent / value).resolve())
    if "component_ledger_path" in normalized["model"] and normalized["engine"]["adapter"] not in (
        "kvmem",
        "ninfer",
    ):
        normalized["model"]["component_ledger_path"] = str(
            (source.parent / normalized["model"]["component_ledger_path"]).resolve()
        )
    for key in ("parameter_evidence", "service_evidence"):
        normalized["evidence"][key] = [
            str((source.parent / value).resolve()) for value in normalized["evidence"][key]
        ]
    return normalized


def verify_rendered_config(path: str | Path, content: str, expected: dict) -> bool:
    """Verify rendered TOML normalizes identically to expected without re-parsing the bundle JSON."""
    source = Path(path).resolve()
    try:
        incoming = tomllib.loads(content)
        normalized = _normalize_parsed_config(incoming, source)
    except (tomllib.TOMLDecodeError, UnicodeError, ContractError):
        return False
    if normalized != expected:
        return False
    try:
        st = source.stat()
        st_key = (str(source), st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
        config_doc = Document.parse("config", normalized)
        _CONFIG_DOC_CACHE.pop(st_key, None)
        _CONFIG_DOC_CACHE[st_key] = (
            content.encode("utf-8"),
            config_doc,
            normalized["bundle"]["path"],
            normalized["bundle"]["version"],
        )
        while len(_CONFIG_DOC_CACHE) > 16:
            _CONFIG_DOC_CACHE.pop(next(iter(_CONFIG_DOC_CACHE)))
    except (OSError, ContractError):
        pass
    return True


def _load_bundle_document(bundle_path: Path) -> tuple[str, Document]:
    from inferyard.bundles.registry import _RESOLVED_BUNDLE_CACHE
    from inferyard.evidence.formats import require_input

    st = bundle_path.stat()
    cache_key = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
    cached = _BUNDLE_DOC_CACHE.get(cache_key)
    if cached is not None:
        return cached
    bundle_raw = read_document(bundle_path)
    digest = hashlib.sha256(bundle_raw).digest()
    sha_cached = _BUNDLE_SHA_CACHE.get(digest)
    if sha_cached is not None:
        version, doc = sha_cached
    elif (reg_doc := _RESOLVED_BUNDLE_CACHE.get(digest)) is not None:
        version = str(reg_doc.to_dict()["version"])
        doc = reg_doc
        _BUNDLE_SHA_CACHE[digest] = (version, doc)
    else:
        try:
            bundle_data = strict_json_loads(bundle_raw.decode("utf-8"))
        except UnicodeError as exc:
            raise ContractError("bundle", "invalid UTF-8") from exc
        require_input(bundle_data, "bundle")
        doc = Document.parse("bundle", bundle_data)
        version = str(bundle_data["version"])
        _BUNDLE_SHA_CACHE.pop(digest, None)
        _BUNDLE_SHA_CACHE[digest] = (version, doc)
        while len(_BUNDLE_SHA_CACHE) > 16:
            _BUNDLE_SHA_CACHE.pop(next(iter(_BUNDLE_SHA_CACHE)))
    try:
        after = bundle_path.stat()
        if (after.st_dev, after.st_ino, after.st_size, after.st_mtime_ns) == cache_key:
            _BUNDLE_DOC_CACHE.pop(cache_key, None)
            _BUNDLE_DOC_CACHE[cache_key] = (version, doc)
            while len(_BUNDLE_DOC_CACHE) > 24:
                _BUNDLE_DOC_CACHE.pop(next(iter(_BUNDLE_DOC_CACHE)))
    except OSError:
        pass
    return version, doc


def cache_bundle_document(bundle_path: Path, version: str, doc: Document) -> None:
    try:
        st = bundle_path.stat()
        cache_key = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
        _BUNDLE_DOC_CACHE.pop(cache_key, None)
        _BUNDLE_DOC_CACHE[cache_key] = (version, doc)
        while len(_BUNDLE_DOC_CACHE) > 24:
            _BUNDLE_DOC_CACHE.pop(next(iter(_BUNDLE_DOC_CACHE)))
        canon_digest = hashlib.sha256(doc.to_bytes()).digest()
        _BUNDLE_SHA_CACHE.pop(canon_digest, None)
        _BUNDLE_SHA_CACHE[canon_digest] = (version, doc)
        while len(_BUNDLE_SHA_CACHE) > 16:
            _BUNDLE_SHA_CACHE.pop(next(iter(_BUNDLE_SHA_CACHE)))
    except OSError:
        pass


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
    cache_key = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
    if (cached := _BUNDLE_DOC_CACHE.get(cache_key)) is not None:
        doc = cached[1]
        return doc, doc.to_dict()
    bundle_dict = prep_read_json(path)
    require_review(bundle_dict)
    doc = Document.parse("bundle", bundle_dict)
    version = str(bundle_dict["version"])
    cache_bundle_document(path, version, doc)
    return doc, bundle_dict


def load_config(path: str | Path) -> LoadedConfig:
    source = Path(path).resolve()
    st_key = None
    try:
        st = source.stat()
        st_key = (str(source), st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
    except OSError:
        pass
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
    normalized = _normalize_parsed_config(incoming, source)
    bundle_version, bundle = _load_bundle_document(Path(normalized["bundle"]["path"]))
    if bundle_version != normalized["bundle"]["version"]:
        raise ContractError("config.bundle.version", "does not match corpus version")
    config_doc = Document.parse("config", normalized)
    if st_key is not None:
        try:
            after = source.stat()
            if (str(source), after.st_dev, after.st_ino, after.st_size, after.st_mtime_ns) == st_key:
                _CONFIG_DOC_CACHE.pop(st_key, None)
                _CONFIG_DOC_CACHE[st_key] = (
                    raw,
                    config_doc,
                    normalized["bundle"]["path"],
                    normalized["bundle"]["version"],
                )
                while len(_CONFIG_DOC_CACHE) > 16:
                    _CONFIG_DOC_CACHE.pop(next(iter(_CONFIG_DOC_CACHE)))
        except OSError:
            pass
    return LoadedConfig(source, config_doc, bundle, raw, "application/toml")
