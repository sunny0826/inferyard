"""Read-only host identity checks. Never start, stop, or signal the measured service."""

from __future__ import annotations

import hashlib
import ipaddress
import os
import platform
import shutil
import socket
import stat
from dataclasses import dataclass
from pathlib import Path
from urllib.parse import urlsplit

from inferyard.contracts.endpoint import validate_endpoint
from inferyard.contracts.engine_profiles import is_local
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError, EvidenceError, PreflightError
from inferyard.platforms.linux_environment import environment_snapshot, memory_available
from inferyard.platforms.platform_io import filesystem_path
from inferyard.platforms.startup_arguments import sanitized_arguments, verify_process_pipeline

__all__ = [
    "FileIdentity", "cached_hash_file", "check_resources", "environment_snapshot", "hash_file",
    "memory_available", "process_start_ticks", "read_library_manifest", "resolve_loopback_origin",
    "sanitized_arguments", "service_origin", "stat_file", "static_preflight", "verify_listener",
    "verify_process",
]

_HASH_CACHE: dict[tuple[int, str, int, int, int, int, int], FileIdentity] = {}


@dataclass(frozen=True, slots=True)
class FileIdentity:
    path: str
    sha256: str
    size: int
    device: int
    inode: int
    mtime_ns: int

    def unchanged(self) -> bool:
        try:
            cur = Path(self.path).stat()
            return (cur.st_dev, cur.st_ino, cur.st_size, cur.st_mtime_ns) == (
                self.device, self.inode, self.size, self.mtime_ns
            )
        except OSError:
            return False


def _file_identity(path: Path, digest: str, st: os.stat_result) -> FileIdentity:
    return FileIdentity(str(path.resolve()), digest, st.st_size, st.st_dev, st.st_ino, st.st_mtime_ns)


def stat_file(path: Path) -> FileIdentity:
    try:
        st = path.stat()
        if not stat.S_ISREG(st.st_mode):
            raise PreflightError("identity_not_regular_file")
        return _file_identity(path, "", st)
    except OSError as exc:
        raise PreflightError("identity_file_unreadable") from exc


def hash_file(path: Path, expected: str | None = None) -> FileIdentity:
    try:
        with path.open("rb") as stream:
            before = os.fstat(stream.fileno())
            if not stat.S_ISREG(before.st_mode):
                raise PreflightError("identity_not_regular_file")
            digest = hashlib.file_digest(stream, "sha256").hexdigest()
            after = os.fstat(stream.fileno())
        result = _file_identity(path, digest, after)
        if (before.st_size, before.st_mtime_ns, before.st_ino) != (
            after.st_size, after.st_mtime_ns, after.st_ino
        ) or not result.unchanged():
            raise PreflightError("identity_file_changed_during_hash")
        if expected is not None and digest != expected:
            raise PreflightError("identity_hash_mismatch")
        return result
    except OSError as exc:
        raise PreflightError("identity_file_unreadable") from exc


def _cache_key(resolved: str, st: os.stat_result):
    return (id(hash_file), resolved, st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns)


def cached_hash_file(path: Path, expected: str | None = None) -> FileIdentity:
    """Reuse SHA-256 across checks within one process when file stat metadata is unchanged."""
    target = Path(path)
    try:
        resolved, st = str(target.resolve()), target.stat()
    except OSError as exc:
        raise PreflightError("identity_file_unreadable") from exc
    if not stat.S_ISREG(st.st_mode):
        raise PreflightError("identity_not_regular_file")
    key = _cache_key(resolved, st) if st.st_ino != 0 else None
    if key is not None and (cached := _HASH_CACHE.get(key)) is not None and cached.unchanged():
        if expected is not None and cached.sha256 != expected:
            raise PreflightError("identity_hash_mismatch")
        return cached
    computed = hash_file(target, expected)
    if key is not None:
        try:
            if _cache_key(resolved, target.stat()) == key:
                _HASH_CACHE.pop(key, None)
                _HASH_CACHE[key] = computed
                while len(_HASH_CACHE) > 64:
                    _HASH_CACHE.pop(next(iter(_HASH_CACHE)))
        except OSError:
            pass
    return computed


def process_start_ticks(pid: int, proc_root: Path = Path("/proc")) -> int:
    if proc_root == Path("/proc"):
        if platform.system() == "Darwin":
            from inferyard.platforms.macos_identity import process_start_ticks as delegate

            return delegate(pid)
        if os.name == "nt":
            from inferyard.platforms.windows_identity import process_start_ticks as delegate

            return delegate(pid)
    try:
        return int((proc_root / str(pid) / "stat").read_text().rsplit(")", 1)[1].split()[19])
    except (OSError, ValueError, IndexError) as exc:
        raise PreflightError("service_process_unavailable") from exc


def resolve_loopback_origin(url: str) -> tuple[str, str, int]:
    """Resolve once and return a numeric origin to prevent DNS rebinding later."""
    validate_endpoint(url)
    return _resolve_origin(url, check=True)


def service_origin(url: str) -> tuple[str, str, int]:
    """Locate a listener; leave transport validation and pinning to its adapter."""
    _, address, port = _resolve_origin(url, check=False)
    return url, address, port


def _resolve_origin(url, *, check):
    parsed = urlsplit(url)
    port = parsed.port or (443 if parsed.scheme == "https" else 80)
    if parsed.hostname == "localhost":
        addresses = {item[4][0] for item in socket.getaddrinfo("localhost", port, type=socket.SOCK_STREAM)}
        if not addresses or (check and any(not ipaddress.ip_address(a).is_loopback for a in addresses)):
            raise PreflightError("localhost_resolved_outside_loopback")
        address = "127.0.0.1" if "127.0.0.1" in addresses else sorted(addresses)[0]
    else:
        address = parsed.hostname
    host = f"[{address}]" if ":" in address else address
    return f"{parsed.scheme}://{host}:{port}", address, port


def _socket_address(encoded: str, ipv6: bool) -> str:
    raw = bytes.fromhex(encoded)
    raw = b"".join(raw[i : i + 4][::-1] for i in range(0, 16, 4)) if ipv6 else raw[::-1]
    return str(ipaddress.ip_address(raw))


def _linux_table_inodes(table: Path, table_v6: bool, allowed: tuple[str, ...], port: int) -> list[str]:
    matches: list[str] = []
    for line in table.read_text().splitlines()[1:]:
        fields = line.split()
        encoded, encoded_port = fields[1].split(":")
        if fields[3] == "0A" and int(encoded_port, 16) == port and _socket_address(encoded, table_v6) in allowed:
            matches.append(fields[9])
    return matches


def _linux_listener_inodes(pid: int, address: str, port: int, proc_root: Path) -> list[str]:
    net_dir = proc_root / str(pid) / "net"
    if ":" in address:
        return _linux_table_inodes(net_dir / "tcp6", True, (address, "::"), port)
    if v4 := _linux_table_inodes(net_dir / "tcp", False, (address, "0.0.0.0"), port):
        return v4
    try:
        return _linux_table_inodes(net_dir / "tcp6", True, ("::", str(ipaddress.IPv6Address(f"::ffff:{address}"))), port)
    except FileNotFoundError:
        return []


def _linux_owned_socket_inodes(pid: int, proc_root: Path) -> set[str]:
    return {
        target[8:-1]
        for entry in (proc_root / str(pid) / "fd").iterdir()
        if (target := os.readlink(entry)).startswith("socket:[")
    }


def verify_listener(pid: int, address: str, port: int, proc_root: Path = Path("/proc")) -> str:
    if proc_root == Path("/proc"):
        if platform.system() == "Darwin":
            from inferyard.platforms.macos_identity import verify_listener as delegate

            return delegate(pid, address, port)
        if os.name == "nt":
            from inferyard.platforms.windows_identity import verify_listener as delegate

            return delegate(pid, address, port)
    try:
        owned = _linux_owned_socket_inodes(pid, proc_root)
        matches = _linux_listener_inodes(pid, address, port, proc_root)
        if matches and all(inode in owned for inode in matches):
            return matches[0]
    except (OSError, ValueError, IndexError) as exc:
        raise PreflightError("listener_identity_unavailable") from exc
    raise PreflightError("endpoint_pid_mismatch")


def verify_process(
    config: dict,
    model: FileIdentity,
    engine: FileIdentity,
    address: str,
    port: int,
    proc_root: Path = Path("/proc"),
    *,
    bound_files=None,
) -> dict:
    if is_local(config):
        from inferyard.platforms.local_engines import verify_bound_service

        return verify_bound_service(config, bound_files=bound_files)
    if config["engine"].get("adapter") in ("kvmem", "ninfer"):
        if platform.system() != "Windows":
            raise PreflightError("lab_adapter_requires_windows")
        from inferyard.platforms.lab_identity import verify_process as lab_process

        return lab_process(config, model, engine, address, port)
    if proc_root == Path("/proc"):
        if platform.system() == "Darwin":
            from inferyard.platforms.macos_identity import verify_process as macos_process

            return macos_process(config, model, engine, address, port, bound_files=bound_files)
        if os.name == "nt":
            from inferyard.platforms.windows_identity import verify_process as windows_process

            return windows_process(config, model, engine, address, port)

    def _has_slots_debug(d: Path) -> bool:
        return [
            item.partition(b"=")[2]
            for item in (d / "environ").read_bytes().split(b"\0")
            if item.partition(b"=")[0] == b"LLAMA_SERVER_SLOTS_DEBUG"
        ] == [b"1"]

    return verify_process_pipeline(
        config, model, engine,
        get_start_ticks=lambda pid: process_start_ticks(pid, proc_root),
        open_process=lambda pid: proc_root / str(pid),
        match_exe=lambda d, eng: ((st := (d / "exe").stat()).st_dev, st.st_ino) == (eng.device, eng.inode),
        read_args=lambda d, _pid: (d / "cmdline").read_bytes().decode("utf-8").rstrip("\0").split("\0")[1:],
        has_slots_debug=_has_slots_debug,
        read_cwd=lambda d: d / "cwd",
        check_listener=lambda _d, pid, _pre: {"listener_inode": verify_listener(pid, address, port, proc_root)},
        model_binding="verified_startup_file_inode",
        error_types=(OSError, UnicodeError, ValueError, IndexError),
    )


def check_resources(config: dict, available: int, free_disk: int) -> None:
    if type(available) is not int:
        raise PreflightError("system_memory_unavailable")
    if available < config["output"]["min_available_memory_bytes"]:
        raise PreflightError("insufficient_available_memory")
    if free_disk < config["output"]["min_disk_bytes"]:
        raise PreflightError("insufficient_output_disk")


def read_library_manifest(config: dict):
    """Read the declared lab library manifest; unreadable or malformed input is evidence-invalid."""
    path = filesystem_path(config["engine"]["runtime_library_manifest"])
    try:
        return strict_json_loads(Path(path).read_bytes().decode("utf-8"))
    except (OSError, UnicodeError, ContractError) as exc:
        raise EvidenceError("invalid_json_evidence") from exc


def _append_library_manifest(config: dict, identities: list[FileIdentity]) -> None:
    if not (manifest_raw := config["engine"].get("runtime_library_manifest")):
        return
    try:
        manifest = strict_json_loads(Path(manifest_raw).read_text())
        if not isinstance(manifest, dict) or not manifest:
            raise PreflightError("invalid_library_manifest")
        engine_dir = Path(config["engine"]["binary_path"]).parent
        for filename, digest in manifest.items():
            if Path(filename).name != filename or not isinstance(digest, str) or len(digest) != 64:
                raise PreflightError("invalid_library_manifest")
            lib_path = engine_dir / filename
            if lib_path.resolve() == Path(identities[1].path):
                if digest != identities[1].sha256:
                    raise PreflightError("identity_hash_mismatch")
                continue
            identities.append(stat_file(lib_path))
    except (OSError, ContractError) as exc:
        raise PreflightError("library_manifest_unreadable") from exc


def _attach_backend_gpu(environment: dict, system: str, backend: str) -> None:
    if backend == "metal":
        from inferyard.platforms.macos_identity import metal_capability

        environment.update(metal_capability())
    elif backend == "cuda":
        from inferyard.platforms.device_preflight import nvidia_snapshot

        if (gpu := nvidia_snapshot())["status"] != "observed":
            raise PreflightError("cuda_device_unavailable")
        environment["gpu"] = {"backend": "cuda", "source": "nvidia-smi", "devices": gpu["devices"]}
    elif backend == "hip":
        from inferyard.platforms.device_gpu import amd_linux_snapshot, amd_windows_snapshot

        gpu = amd_windows_snapshot() if system == "Windows" else amd_linux_snapshot()
        if gpu["status"] != "observed":
            raise PreflightError("hip_device_unavailable")
        environment["gpu"] = {"backend": "hip", "source": gpu.get("source") or "rocm", "devices": gpu["devices"]}


def static_preflight(
    config: dict, *, diagnostic=False, environment_policy=None
) -> tuple[dict, list[FileIdentity]]:
    system, backend = platform.system(), config["engine"].get("backend", "cpu")
    if system not in ("Linux", "Windows", "Darwin"):
        raise PreflightError("unsupported_platform")
    if (backend == "metal" and system != "Darwin") or (backend in ("cuda", "hip") and system == "Darwin"):
        raise PreflightError("unsupported_backend_platform")
    origin, address, port = service_origin(config["endpoint"]["url"])
    local_identity = {}
    if is_local(config):
        from inferyard.platforms.local_engines import preflight_assets, verify_bound_service

        local_identity, identities = preflight_assets(config)
        process = verify_bound_service(config, bound_files=identities)
    elif config["engine"].get("adapter") in ("kvmem", "ninfer"):
        if system != "Windows":
            raise PreflightError("lab_adapter_requires_windows")
        from inferyard.platforms.lab_identity import bind_files

        identities = bind_files(config, read_library_manifest(config))
    else:
        identities = [
            stat_file(Path(config["model"]["local_path"])),
            hash_file(Path(config["engine"]["binary_path"]), config["engine"]["binary_sha256"]),
            hash_file(Path(config["model"]["template_path"]), config["model"]["template_sha256"]),
        ]
        _append_library_manifest(config, identities)
    if not is_local(config):
        process = verify_process(config, identities[0], identities[1], address, port, bound_files=identities)
    environment = environment_snapshot()
    _attach_backend_gpu(environment, system, backend)
    ancestor = Path(config["output"]["root"])
    while not ancestor.exists():
        ancestor = ancestor.parent
    disk_free = shutil.disk_usage(ancestor).free
    check_resources(config, environment["mem_available_bytes"], disk_free)
    from inferyard.contracts.environment_admission import admission

    environment_admission = admission(
        config["conditions"], environment, diagnostic=diagnostic, policy=environment_policy
    )
    if environment_admission["blockers"]:
        raise PreflightError("frozen_environment_mismatch")
    if not all(item.unchanged() for item in identities):
        raise PreflightError("identity_file_changed")
    return {
        **local_identity,
        "origin": origin,
        "process": process,
        "environment": environment,
        "verification": "verified",
        "environment_admission": environment_admission,
        "device_preflight": {"hardware": {"disk_free_bytes": disk_free}},
    }, identities
