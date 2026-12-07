"""Bind same-user local engine listener, process ownership and local model."""

import hashlib
import os
import platform
from collections.abc import Sequence
from collections.abc import Iterable
from pathlib import Path
from types import ModuleType
from typing import Protocol

from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES
from inferyard.errors import PreflightError
from inferyard.platforms import engine_fit_macos as native
from inferyard.platforms.identity import (
    FileIdentity, cached_hash_file, process_start_ticks, service_origin,
)
from inferyard.platforms.local_engines.assets import JsonObject, assets, bound_json
from inferyard.platforms.local_engines.installation import check_family_platform, darwin
from inferyard.platforms.local_engines.startup import validate_startup
from inferyard.platforms.local_engines.workers import format_worker_row, observe_workers
from inferyard.platforms.macos_identity import _listener_identity
from inferyard.platforms.macos_process import tcp_listener_records

DEFINITION = "local-engine-binding.v1"
_CACHE_LIMIT = 8

type Stamp = tuple[int, int, int, int, int]
type StampGroup = tuple[tuple[tuple[str, Stamp], ...], tuple[tuple[str, Stamp], ...]]
type AssetKey = tuple[str, str, str, str, str, str, str, str, str, int, tuple[tuple[str, str], ...]]
type CachedAssets = tuple[JsonObject, list[FileIdentity], list[FileIdentity], StampGroup]

_ASSET_CACHE: dict[AssetKey, CachedAssets] = {}


def _asset_key(config: JsonObject) -> AssetKey:
    engine, model = config["engine"], config["model"]
    env = engine.get("environment") or {}
    return (
        str(engine["family"]), str(engine["installation_path"]), str(engine["installation_sha256"]),
        str(engine.get("polystrata_config_path") or ""), str(engine.get("polystrata_config_sha256") or ""),
        str(model["local_path"]), str(model["kind"]), str(model["template_path"]), str(model["template_sha256"]),
        int(config.get("conditions", {}).get("context_size") or 0),
        tuple(sorted((str(k), str(v)) for k, v in env.items())),
    )


def _stamp(path: Path | str) -> Stamp:
    info = Path(path).stat()
    return info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns


def _stamps(identities: Sequence[FileIdentity]) -> StampGroup | None:
    try:
        files = [(item.path, _stamp(item.path)) for item in identities]
        parents = sorted({str(Path(item.path).parent) for item in identities})
        return tuple(files), tuple((path, _stamp(path)) for path in parents)
    except OSError:
        return None


def _stamps_unchanged(stamps: StampGroup | None) -> bool:
    if not stamps:
        return False
    try:
        return all(_stamp(path) == expected for group in stamps for path, expected in group)
    except OSError:
        return False


def _remember(
    config: JsonObject, runtime: JsonObject, runtime_files: list[FileIdentity], asset_files: list[FileIdentity]
) -> None:
    identities = (*runtime_files, *asset_files)
    if not all(item.unchanged() for item in identities) or (stamps := _stamps(identities)) is None:
        return
    key = _asset_key(config)
    _ASSET_CACHE.pop(key, None)
    _ASSET_CACHE[key] = (runtime, runtime_files, asset_files, stamps)
    while len(_ASSET_CACHE) > _CACHE_LIMIT:
        _ASSET_CACHE.pop(next(iter(_ASSET_CACHE)))


def _cached(config: JsonObject) -> CachedAssets | None:
    value = _ASSET_CACHE.get(_asset_key(config))
    return value if value is not None and _stamps_unchanged(value[3]) else None


def validate_binding(binding: JsonObject, config: JsonObject) -> JsonObject:
    from inferyard.platforms.local_engines.installation import validate_binding as validate

    return validate(binding, config)


def _binding_model(family: str, model: Path, info: os.stat_result) -> JsonObject:
    return {
        "engine": family, "path": str(model), "device": info.st_dev, "inode": info.st_ino,
        "source": "verified_startup_directory_identity" if model.is_dir() else "verified_startup_file_identity",
    }


def _require_family_platform(family: str) -> None:
    if family in (*STRATA_SERVER_FAMILIES, "llama-cpp"):
        check_family_platform(family)
    else:
        darwin()


def _psutil_process_state(pid: int, psutil: ModuleType) -> tuple[int, list[str], bytes, Path, Path]:
    proc = psutil.Process(pid)
    start, arguments = process_start_ticks(pid), list(proc.cmdline())
    raw = b"\0".join(os.fsencode(arg) for arg in arguments) + b"\0"
    return start, arguments, raw, Path(proc.exe()).resolve(strict=True), Path(proc.cwd()).resolve(strict=True)


def _verify_same_user(proc, psutil: ModuleType) -> None:
    if platform.system() == "Windows":
        if hasattr(proc, "username"):
            current, owner = psutil.Process().username(), proc.username()
            if not all(isinstance(v, str) and v for v in (current, owner)) or current.casefold() != owner.casefold():
                raise PreflightError("local_engine_service_user_mismatch")
        return
    if hasattr(proc, "uids") and hasattr(os, "getuid") and getattr(proc.uids(), "real", None) != os.getuid():
        raise PreflightError("local_engine_service_user_mismatch")


class _ProcLike(Protocol):
    pid: int

    def children(self, recursive: bool = False) -> Iterable[_ProcLike]: ...


class _AddrLike(Protocol):
    ip: str
    port: int


class _ConnLike(Protocol):
    status: str | None
    laddr: _AddrLike | None
    pid: int | None


def _allowed_listener_pids(psutil: ModuleType, proc: _ProcLike | None, pid: int) -> set[int]:
    allowed = {pid}
    if platform.system() != "Windows":
        return allowed
    if proc is None:
        proc_cls = getattr(psutil, "Process", None)
        if not callable(proc_cls):
            return allowed
        root = proc_cls(pid)
    else:
        root = proc
    children_fn = getattr(root, "children", None)
    if not callable(children_fn):
        return allowed
    try:
        for child in children_fn(recursive=True):
            try:
                _verify_same_user(child, psutil)
                allowed.add(int(child.pid))
            except (OSError, PreflightError, psutil.Error):
                continue
    except (OSError, psutil.Error):
        pass
    return allowed


def _tcp_listen_pids(all_conns: Iterable[_ConnLike], wildcards: tuple[str, ...], port: int) -> list[int | None]:
    return [
        getattr(c, "pid", None) for c in all_conns
        if getattr(c, "status", None) == "LISTEN" and c.laddr and c.laddr.port == port and c.laddr.ip in wildcards
    ]


def _psutil_listener_identity(psutil: ModuleType, proc: _ProcLike | None, pid: int, address: str, port: int) -> str:
    wildcards = (address, "::") if ":" in address else (address, "0.0.0.0", "::")
    if not callable(system_getter := getattr(psutil, "net_connections", None)):
        raise PreflightError("local_engine_listener_unverifiable")
    try:
        all_conns = system_getter(kind="tcp")
    except (OSError, PermissionError, psutil.Error) as exc:
        raise PreflightError("local_engine_listener_unverifiable") from exc
    matched_pids = _tcp_listen_pids(all_conns, wildcards, port)
    allowed_pids = _allowed_listener_pids(psutil, proc, pid)
    if not matched_pids or any(mp not in allowed_pids for mp in matched_pids):
        raise PreflightError("local_engine_listener_mismatch")
    owner_pid = pid if pid in matched_pids else min(int(mp) for mp in matched_pids if mp is not None)
    return f"tcp://{address}:{port}/pid:{owner_pid}"


def _direct_bind(
    config: JsonObject, declaration: JsonObject, psutil: ModuleType, *,
    read_state, resolve_listener, listener_source: str, verify_user: bool = False,
) -> JsonObject:
    endpoint = config["endpoint"]
    pid = endpoint["server_pid"]
    proc = psutil.Process(pid) if verify_user else None
    if verify_user:
        _verify_same_user(proc, psutil)
    state = read_state(pid, psutil)
    start, arguments, _raw, executable, cwd = state
    if start != endpoint["process_start_ticks"]:
        raise PreflightError("local_engine_pid_reused")
    validate_startup(config, declaration, arguments, executable, cwd)
    canonical_raw = b"\0".join(os.fsencode(a) for a in [declaration["executable"], *config["engine"]["startup_args"]]) + b"\0"
    identity = cached_hash_file(executable)
    origin, address, port = service_origin(endpoint["url"])
    listener = resolve_listener(proc, pid, address, port)
    model = Path(config["model"]["local_path"]).resolve(strict=True)
    info = model.stat()
    if read_state(pid, psutil) != state:
        raise PreflightError("local_engine_service_changed")
    return {
        "pid": pid, "start_ticks": start, "origin": origin, "address": address, "port": port,
        "executable_sha256": identity.sha256, "argv_sha256": hashlib.sha256(canonical_raw).hexdigest(),
        "cwd_sha256": hashlib.sha256(os.fsencode(cwd)).hexdigest(), "listener_inode": None,
        "listener_identity": listener, "listener_source": listener_source,
        "model_binding": _binding_model(config["engine"]["family"], model, info),
    }


def _darwin_listener(_proc, pid: int, address: str, port: int) -> str:
    listener = _listener_identity(pid, address, port, tcp_listener_records(pid))
    native.unique_listener(pid, address, port)
    return listener


def _direct(config: JsonObject, declaration: JsonObject, _runtime_files: list[FileIdentity], psutil: ModuleType) -> JsonObject:
    return _direct_bind(
        config, declaration, psutil, read_state=native.service_process_state,
        resolve_listener=_darwin_listener, listener_source="lsof:TCP:LISTEN:pid",
    )


def _direct_cross_platform(
    config: JsonObject, declaration: JsonObject, _runtime_files: list[FileIdentity], psutil: ModuleType
) -> JsonObject:
    return _direct_bind(
        config, declaration, psutil, read_state=_psutil_process_state,
        resolve_listener=lambda proc, pid, addr, port: _psutil_listener_identity(psutil, proc, pid, addr, port),
        listener_source="psutil:TCP:LISTEN:pid", verify_user=True,
    )


def _observe_workers_cross_platform(pid: int, psutil: ModuleType) -> list[JsonObject]:
    seen_pids, rows = set(), []
    for child_proc in psutil.Process(pid).children(recursive=True):
        child = child_proc.pid
        if child in seen_pids or child == pid:
            raise PreflightError("local_engine_worker_tree_changed")
        seen_pids.add(child)
        _verify_same_user(child_proc, psutil)
        start, _, raw, executable, cwd = _psutil_process_state(child, psutil)
        rows.append(format_worker_row(child, child_proc.ppid(), start, raw, executable, cwd))
    return sorted(rows, key=lambda row: row["pid"])


def _bind(config: JsonObject, runtime: JsonObject, runtime_files: list[FileIdentity]) -> JsonObject:
    declaration, engine, endpoint = runtime["installation"], config["engine"], config["endpoint"]
    worker_environment = declaration.get("worker_environment", engine["environment"])
    psutil = native.psutil_module()
    use_darwin = platform.system() == "Darwin" or engine["family"] not in (*STRATA_SERVER_FAMILIES, "llama-cpp")
    try:
        if engine["family"] == "lmstudio":
            service = native.bind_service(
                "lmstudio", config["model"]["local_path"], endpoint["server_pid"], endpoint["url"],
                lms_path=declaration["executable"], models_root=declaration["models_root"],
                served_model=engine["served_model"],
            )
            if service["start_ticks"] != endpoint["process_start_ticks"]:
                raise PreflightError("local_engine_pid_reused")
            state = native.service_process_state(endpoint["server_pid"], psutil)
            if state[1] != engine["startup_args"] or str(state[4]) != engine["working_directory"]:
                raise PreflightError("local_engine_startup_mismatch")
        elif use_darwin:
            service = _direct(config, declaration, runtime_files, psutil)
        else:
            service = _direct_cross_platform(config, declaration, runtime_files, psutil)
        service["workers"] = (
            observe_workers(endpoint["server_pid"], psutil, runtime_files, worker_environment, family=engine["family"])
            if use_darwin
            else _observe_workers_cross_platform(endpoint["server_pid"], psutil)
        )
        result = {
            "schema_version": 3, "definition": DEFINITION,
            "installation_sha256": engine["installation_sha256"], "service": service,
        }
        validate_binding(result, config)
        return result
    except (OSError, ValueError, IndexError, psutil.Error) as exc:
        raise PreflightError("local_engine_service_unavailable") from exc


def bind_service(config: JsonObject) -> JsonObject:
    _require_family_platform(config["engine"]["family"])
    runtime, runtime_files, asset_files = assets(config)
    result = _bind(config, runtime, runtime_files)
    _remember(config, runtime, runtime_files, asset_files)
    return result


def verify_bound_service(config: JsonObject, *, bound_files: Sequence[FileIdentity] | None = None) -> JsonObject:
    endpoint = config["endpoint"]
    binding, _ = bound_json(endpoint["binding_path"], endpoint["binding_sha256"])
    validate_binding(binding, config)
    if bound_files is not None and any(not item.unchanged() for item in bound_files):
        raise PreflightError("local_engine_bound_file_changed")
    _require_family_platform(config["engine"]["family"])
    if (cached := _cached(config)) is None:
        runtime, runtime_files, asset_files = assets(config)
        _remember(config, runtime, runtime_files, asset_files)
    else:
        runtime, runtime_files, _, _ = cached
    current = _bind(config, runtime, runtime_files)
    if current != binding:
        raise PreflightError("local_engine_bound_service_changed")
    service = current["service"]
    if not isinstance(service, dict):
        raise PreflightError("local_engine_bound_service_changed")
    return service
