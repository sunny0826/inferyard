"""Validate sealed local identities without reopening paths or observing services."""

from __future__ import annotations

import hashlib
import os
from collections.abc import Sequence
from pathlib import PurePosixPath
from typing import TYPE_CHECKING

from inferyard.contracts.local_engines import (
    is_absolute_path, parse_absolute_path, validate_installation_environment,
)
from inferyard.contracts.validation import validate_value, json_bytes
from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.local_engines.installation import RUNTIME_SCHEMA as RUNTIME, validate_binding
from inferyard.platforms.local_engines.startup import validate_arguments

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord
    from inferyard.platforms.identity import FileIdentity


def _require(value):
    if not value:
        raise ContractError("identity.local_engine", "frozen local identity mismatch")


def _validate_runtime_roots(runtime: JSONRecord) -> None:
    root_names = set()
    for root in runtime["roots"]:
        _require(is_absolute_path(root["path"]) and root["path"] not in root_names)
        root_names.add(root["path"])
        entry_names = [row["path"] for row in root["entries"]]
        _require(entry_names == sorted(set(entry_names)))
        for row in root["entries"]:
            rel_ok = not PurePosixPath(row["path"]).is_absolute() and all(
                part not in ("", ".", "..") for part in row["path"].split("/")
            )
            _require(rel_ok)


def _build_file_inventory(
    files: Sequence[JSONRecord | FileIdentity],
) -> dict[str, tuple[str, int]]:
    inventory: dict[str, tuple[str, int]] = {}
    for item in files:
        if isinstance(item, dict):
            path, sha, size = str(item["path"]), str(item["sha256"]), int(item["size"])
        else:
            path, sha, size = item.path, item.sha256, item.size
        _require(path not in inventory or inventory[path] == (sha, size))
        inventory[path] = (sha, size)
    return inventory


def _validate_frozen_documents(
    config: JSONRecord,
    runtime: JSONRecord,
    binding: JSONRecord,
    inventory: dict[str, tuple[str, int]],
) -> None:
    engine, model = config["engine"], config["model"]
    documents = (
        (runtime, engine["installation_path"], engine["installation_sha256"]),
        (binding, config["endpoint"]["binding_path"], config["endpoint"]["binding_sha256"]),
    )
    for document, path, expected in documents:
        content = json_bytes(document)
        _require(hashlib.sha256(content).hexdigest() == expected)
        _require(inventory.get(path) == (expected, len(content)))
    _require(inventory.get(model["template_path"], (None,))[0] == model["template_sha256"])
    if engine["family"] in STRATA_SERVER_FAMILIES:
        _require(
            inventory.get(engine["polystrata_config_path"], (None,))[0]
            == engine["polystrata_config_sha256"]
        )


def validate_frozen_identity(
    config: JSONRecord,
    local_identity: JSONRecord,
    *,
    files: Sequence[JSONRecord | FileIdentity],
) -> JSONRecord:
    """Check canonical document hashes, closed fields and binding correspondence."""
    _require(
        isinstance(local_identity, dict)
        and {"runtime", "binding"} <= set(local_identity) <= {"runtime", "binding", "model_assets"}
    )
    runtime, binding = local_identity["runtime"], local_identity["binding"]
    validate_value(runtime, RUNTIME, "identity.local_engine.runtime")
    try:
        service = validate_binding(binding, config)
    except PreflightError as exc:
        raise ContractError("identity.local_engine.binding", "frozen binding mismatch") from exc
    engine, model = config["engine"], config["model"]
    declaration = runtime["installation"]
    validate_installation_environment(declaration)
    _require(declaration["family"] == engine["family"])
    _require(declaration["environment"] == engine["environment"])
    if engine["family"] not in STRATA_SERVER_FAMILIES:
        _require(declaration["working_directory"] == engine["working_directory"])
    try:
        validate_arguments(config)
    except PreflightError as exc:
        raise ContractError("identity.local_engine", "invalid frozen startup") from exc
    arguments = [declaration["executable"], *engine["startup_args"]]
    raw = b"\0".join(os.fsencode(arg) for arg in arguments) + b"\0"
    _require(service["argv_sha256"] == hashlib.sha256(raw).hexdigest())
    _require(
        service["cwd_sha256"]
        == hashlib.sha256(os.fsencode(engine["working_directory"])).hexdigest()
    )
    _validate_runtime_roots(runtime)
    _require(model["kind"] in ("gguf", "directory", "strata"))
    _require(parse_absolute_path(model["local_path"]) is not None)
    inventory = _build_file_inventory(files)
    _validate_frozen_documents(config, runtime, binding, inventory)
    return service
