"""Lightweight local engine runtime, template, and binding verification without weight hashing."""

import hashlib
import json
from pathlib import Path

from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES
from inferyard.contracts.validation import json_bytes, strict_json_loads
from inferyard.errors import PreflightError
from inferyard.platforms.identity import FileIdentity, cached_hash_file
from inferyard.platforms.local_engines.installation import verify_installation

from collections.abc import Mapping, Sequence

type JsonScalar = str | int | float | bool | None
type JsonTree = JsonScalar | Sequence[JsonTree] | Mapping[str, JsonTree]
type JsonObject = dict[str, JsonTree]

_BOUND_JSON_CACHE: dict[tuple[int, int, int, int, str], str] = {}


def _cache_key(identity: FileIdentity) -> tuple[int, int, int, int, str]:
    return (identity.device, identity.inode, identity.size, identity.mtime_ns, identity.sha256)


def _store_cache(key: tuple[int, int, int, int, str], text: str) -> None:
    _BOUND_JSON_CACHE.pop(key, None)
    _BOUND_JSON_CACHE[key] = text
    while len(_BOUND_JSON_CACHE) > 32:
        _BOUND_JSON_CACHE.pop(next(iter(_BOUND_JSON_CACHE)))


def _read_verified_json(path: Path, identity: FileIdentity) -> tuple[bytes, JsonObject]:
    try:
        raw = path.read_bytes()
    except OSError as exc:
        raise PreflightError("local_engine_json_unreadable") from exc
    if hashlib.sha256(raw).hexdigest() != identity.sha256:
        raise PreflightError("identity_file_changed_during_hash")
    try:
        return raw, strict_json_loads(raw.decode("utf-8"))
    except (UnicodeError, ValueError) as exc:
        raise PreflightError("local_engine_json_unreadable") from exc


def seed_bound_json_cache(path: Path, expected_sha256: str, canonical_raw: bytes) -> None:
    try:
        identity = cached_hash_file(path, expected_sha256)
        _store_cache(_cache_key(identity), canonical_raw.decode("utf-8"))
    except (OSError, UnicodeError, PreflightError):
        pass


def bound_json(path: str | Path, digest: str | None = None) -> tuple[JsonObject, FileIdentity]:
    target = Path(path)
    identity = cached_hash_file(target, digest)
    key = _cache_key(identity)
    if (cached := _BOUND_JSON_CACHE.get(key)) is not None:
        return json.loads(cached), identity
    raw, value = _read_verified_json(target, identity)
    if raw != json_bytes(value):
        raise PreflightError("local_engine_frozen_json_not_canonical")
    _store_cache(key, raw.decode("utf-8"))
    return value, identity


def _verify_polystrata_config(config: JsonObject, declaration: JsonObject) -> FileIdentity:
    from inferyard.config.local_engines.polystrata import (
        UPSTREAM_DEFAULT_CONTEXT, inspect_polystrata_payload,
    )
    from inferyard.provisioning.preparation_io import PreparationError

    engine = config["engine"]
    ps_path = Path(engine["polystrata_config_path"])
    ps_file = cached_hash_file(ps_path, engine["polystrata_config_sha256"])
    _, payload = _read_verified_json(ps_path, ps_file)
    if not isinstance(payload, dict):
        raise PreflightError("local_engine_json_unreadable")
    bases = [Path(declaration["working_directory"]), ps_path.parent]
    if declaration.get("data_dir"):
        bases.append(Path(declaration["data_dir"]))
    try:
        asset_path, ctx, _, _ = inspect_polystrata_payload(payload, ps_path, tuple(bases))
    except PreparationError as exc:
        raise PreflightError(exc.reason) from exc
    expected_model = Path(config["model"]["local_path"]).resolve(strict=True)
    if asset_path is None and (
        (ps_path.parent / "tokenizer_config.json").is_file()
        or (ps_path.parent / "chat_template.jinja").is_file()
    ):
        asset_path = ps_path.parent.resolve(strict=True)
    if asset_path is None or asset_path != expected_model:
        raise PreflightError("local_engine_model_argument_mismatch")
    conditions = config.get("conditions")
    effective_ctx = UPSTREAM_DEFAULT_CONTEXT if ctx is None else ctx
    if isinstance(conditions, dict) and "context_size" in conditions and effective_ctx != conditions["context_size"]:
        raise PreflightError("local_engine_context_argument_mismatch")
    return ps_file


def _verify_model_path(model: JsonObject) -> None:
    try:
        model_path = Path(model["local_path"])
        valid = model_path.is_dir() if model["kind"] == "directory" else model_path.is_file()
    except OSError as exc:
        raise PreflightError("local_engine_model_unreadable") from exc
    if not valid:
        raise PreflightError("local_engine_model_unreadable")


def _inspect(config: JsonObject) -> tuple[JsonObject, list[FileIdentity], list[FileIdentity]]:
    engine, model = config["engine"], config["model"]
    runtime, runtime_file = bound_json(engine["installation_path"], engine["installation_sha256"])
    runtime_files = verify_installation(runtime)
    declaration = runtime["installation"]
    if declaration["family"] != engine["family"]:
        raise PreflightError("local_engine_family_mismatch")
    if engine.get("environment", declaration["environment"]) != declaration["environment"]:
        raise PreflightError("local_engine_environment_mismatch")
    extra_files = (
        [_verify_polystrata_config(config, declaration)]
        if engine["family"] in STRATA_SERVER_FAMILIES
        else []
    )
    _verify_model_path(model)
    template_file = cached_hash_file(Path(model["template_path"]), model["template_sha256"])
    return runtime, runtime_files, [runtime_file, template_file, *extra_files]


def assets(config: JsonObject) -> tuple[JsonObject, list[FileIdentity], list[FileIdentity]]:
    return _inspect(config)


def preflight_assets(config: JsonObject) -> tuple[JsonObject, list[FileIdentity]]:
    from inferyard.platforms.local_engines.service import _remember, validate_binding

    runtime, runtime_files, files = _inspect(config)
    _remember(config, runtime, runtime_files, files)
    endpoint = config["endpoint"]
    binding, binding_file = bound_json(endpoint["binding_path"], endpoint["binding_sha256"])
    validate_binding(binding, config)
    return {"local_engine": {"runtime": runtime, "binding": binding}}, [*files, binding_file]
