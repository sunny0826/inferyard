"""Local engine installation, runtime snapshot, and binding schema validation."""

from __future__ import annotations

import ipaddress
import os
import platform
from pathlib import Path
from typing import TYPE_CHECKING
from urllib.parse import urlsplit

from inferyard.contracts.engine_profiles import LOCAL_FAMILIES, STRATA_SERVER_FAMILIES

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord
from inferyard.contracts.local_engines import validate_installation_environment
from inferyard.contracts.schemas_common import HASH, LABEL, NAT, POS, VERSION, array, enum, nullable, obj
from inferyard.contracts.schemas_local_engines import INSTALLATION
from inferyard.contracts.validation import strict_json_loads, validate_value
from inferyard.errors import PreflightError
from inferyard.platforms.identity import cached_hash_file
from inferyard.platforms.local_engines.strata_layout import with_strata_components_environment

RUNTIME = "local-engine-runtime.v1"
_ARCH_ALIASES = {"amd64": "x64", "x86_64": "x64", "arm64": "arm64", "aarch64": "arm64"}
_RUNTIME_KEYS = frozenset({"schema_version", "definition", "installation", "python", "roots", "unresolved_libraries"})

_PYTHON = obj({
    "path": array(LABEL), "prefix": LABEL, "base_prefix": LABEL,
    "paths": obj(dict.fromkeys(("stdlib", "platstdlib", "purelib", "platlib", "include", "platinclude", "scripts", "data"), LABEL)),
    "version": {"type": "array", "items": POS, "minItems": 2, "maxItems": 2},
    "site_packages": LABEL, "import_roots": array(LABEL), "entrypoint_sources": array(LABEL, 1),
})
_ENTRY = obj({"path": LABEL, "sha256": HASH, "size": NAT, "symlink": nullable(LABEL)})
RUNTIME_SCHEMA = obj({
    "schema_version": VERSION, "definition": enum("local-engine-runtime.v1"),
    "installation": INSTALLATION, "python": nullable(_PYTHON),
    "unresolved_libraries": array(obj({"path": LABEL, "dependency": LABEL, "reason": enum("unresolved", "ambiguous_or_outside_inventory")})),
    "roots": array(obj({"path": LABEL, "entries": array(_ENTRY)})),
})
_MODEL_SCHEMA = obj({
    "engine": enum(*LOCAL_FAMILIES), "path": LABEL, "device": NAT, "inode": POS,
    "source": enum("verified_startup_directory_identity", "verified_startup_file_identity"),
})
_SERVICE_SCHEMA = obj({
    "pid": POS, "start_ticks": POS, "origin": LABEL, "address": LABEL,
    "port": {"type": "integer", "minimum": 1, "maximum": 65535},
    "executable_sha256": HASH, "argv_sha256": HASH, "cwd_sha256": HASH,
    "listener_inode": {"type": "null"}, "listener_identity": LABEL,
    "listener_source": enum("lsof:TCP:LISTEN:pid", "psutil:TCP:LISTEN:pid"),
    "model_binding": _MODEL_SCHEMA,
    "workers": array(obj({
        "pid": POS, "parent_pid": POS, "start_ticks": POS,
        "executable_sha256": HASH, "argv_sha256": HASH, "cwd_sha256": HASH,
    })),
})
BINDING_SCHEMA = obj({
    "schema_version": VERSION, "definition": enum("local-engine-binding.v1"),
    "installation_sha256": HASH, "service": _SERVICE_SCHEMA,
})


def _validate_binding_origin(
    service: JSONRecord, endpoint: JSONRecord
) -> tuple[str, str, int]:
    origin = str(endpoint["url"])
    parsed = urlsplit(origin)
    address = str(service["address"]) if parsed.hostname == "localhost" else parsed.hostname
    port = parsed.port or (443 if parsed.scheme == "https" else 80)
    try:
        if not address or not ipaddress.ip_address(address).is_loopback:
            raise PreflightError("local_engine_binding_invalid")
    except ValueError as exc:
        raise PreflightError("local_engine_binding_invalid") from exc
    return origin, address, port


def _validate_binding_workers(service: JSONRecord) -> None:
    identifiers = [row["pid"] for row in service["workers"]]
    if identifiers != sorted(set(identifiers)) or service["pid"] in identifiers:
        raise PreflightError("local_engine_binding_invalid")
    parents = {row["pid"]: row["parent_pid"] for row in service["workers"]}
    for pid in identifiers:
        seen = set()
        while pid != service["pid"]:
            if pid in seen or pid not in parents:
                raise PreflightError("local_engine_binding_invalid")
            seen.add(pid)
            pid = parents[pid]


def validate_binding(binding: JSONRecord, config: JSONRecord) -> JSONRecord:
    validate_value(binding, BINDING_SCHEMA, "local_engine_binding")
    service, engine, endpoint = binding["service"], config["engine"], config["endpoint"]
    if not isinstance(service, dict):
        raise PreflightError("local_engine_binding_invalid")
    expected_origin = _validate_binding_origin(service, endpoint)
    mismatch = (
        binding["installation_sha256"] != engine["installation_sha256"]
        or service["pid"] != endpoint["server_pid"]
        or service["start_ticks"] != endpoint["process_start_ticks"]
        or (service["origin"], service["address"], service["port"]) != expected_origin
        or service["model_binding"]["engine"] != engine["family"]
        or service["model_binding"]["path"] != config["model"]["local_path"]
    )
    if mismatch:
        raise PreflightError("local_engine_binding_invalid")
    _validate_binding_workers(service)
    return service


def darwin():
    if platform.system() != "Darwin" or platform.machine() != "arm64":
        raise PreflightError("local_engine_requires_darwin_arm64")


def _normalized_platform() -> tuple[str, str]:
    machine = platform.machine().lower()
    return platform.system(), _ARCH_ALIASES.get(machine, machine)


def check_family_platform(family: str | None) -> tuple[str, str]:
    if family in (*STRATA_SERVER_FAMILIES, "llama-cpp", "ninfer"):
        current = _normalized_platform()
        if current not in (("Darwin", "arm64"), ("Linux", "x64"), ("Windows", "x64")):
            raise PreflightError("local_engine_platform_unsupported")
        return current
    darwin()
    return _normalized_platform()


def read_json(path):
    try:
        return strict_json_loads(Path(path).read_text(encoding="utf-8"))
    except (OSError, ValueError, UnicodeError) as exc:
        raise PreflightError("local_engine_json_unreadable") from exc


def _normalize_declaration_paths(result: JSONRecord) -> None:
    for key in ("executable", "working_directory", "data_dir"):
        if key not in result:
            continue
        path = Path(result[key])
        if not path.is_absolute():
            raise PreflightError("local_engine_absolute_path_required")
        if not path.exists():
            raise PreflightError("local_engine_locator_missing")
        result[key] = os.path.normpath(str(path)) if key == "executable" else str(path.resolve(strict=True))


def _validate_declaration_roots_and_data(result: JSONRecord) -> None:
    roots = [Path(item) for item in (result.get("runtime_roots") or [result["working_directory"]])]
    if any(not p.is_absolute() or not p.is_dir() for p in roots):
        raise PreflightError("local_engine_runtime_root_invalid")
    result["runtime_roots"] = sorted({str(p.resolve(strict=True)) for p in roots})
    if not Path(result["working_directory"]).is_dir():
        raise PreflightError("local_engine_cwd_invalid")
    if not Path(result["executable"]).is_file():
        raise PreflightError("local_engine_executable_invalid")
    if "data_dir" not in result:
        return
    if result["family"] not in STRATA_SERVER_FAMILIES:
        raise PreflightError("local_engine_data_dir_polystrata_only")
    if not Path(result["data_dir"]).is_dir():
        raise PreflightError("local_engine_data_dir_invalid")


def description(value: JSONRecord) -> JSONRecord:
    validate_value(value, INSTALLATION, "installation")
    result = dict(value)
    _normalize_declaration_paths(result)
    _validate_declaration_roots_and_data(result)
    result = with_strata_components_environment(result)
    validate_installation_environment(result)
    return result


def read_installation(path):
    try:
        return description(read_json(path))
    except OSError as exc:
        raise PreflightError("local_engine_installation_unreadable") from exc


def _freeze(value):
    check_family_platform(value.get("family") if isinstance(value, dict) else None)
    try:
        declaration = description(value)
        if declaration["family"] in STRATA_SERVER_FAMILIES:
            from inferyard.platforms.local_engines.detect_polystrata import validate_polystrata_layout

            validate_polystrata_layout(Path(declaration["working_directory"]), Path(declaration["executable"]))
        exe_resolved = Path(declaration["executable"]).resolve(strict=True)
        identity = cached_hash_file(exe_resolved)
        entry = {"path": exe_resolved.name, "sha256": identity.sha256, "size": identity.size, "symlink": None}
        return {
            "schema_version": 3, "definition": RUNTIME, "installation": declaration, "python": None,
            "roots": [{"path": str(exe_resolved), "entries": [entry]}], "unresolved_libraries": [],
        }, [identity]
    except (OSError, UnicodeError) as exc:
        raise PreflightError("local_engine_runtime_unreadable") from exc


def freeze_installation(value):
    return _freeze(value)[0]


def verify_installation(snapshot):
    family = (
        snapshot["installation"].get("family")
        if isinstance(snapshot, dict) and isinstance(snapshot.get("installation"), dict)
        else None
    )
    check_family_platform(family)
    if (
        not isinstance(snapshot, dict) or set(snapshot) != _RUNTIME_KEYS
        or snapshot["schema_version"] != 3 or snapshot["definition"] != RUNTIME
    ):
        raise PreflightError("local_engine_runtime_invalid")
    validate_value(snapshot, RUNTIME_SCHEMA, "local_engine_runtime")
    return _freeze(snapshot["installation"])[1]
