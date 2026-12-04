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
from inferyard.platforms.startup_arguments import model_argument

__all__ = [
    "FileIdentity",
    "cached_hash_file",
    "check_resources",
    "environment_snapshot",
    "hash_file",
    "memory_available",
    "process_start_ticks",
    "read_library_manifest",
    "resolve_loopback_origin",
    "sanitized_arguments",
    "service_origin",
    "stat_file",
    "static_preflight",
    "verify_listener",
    "verify_process",
]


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
            current = Path(self.path).stat()
            return (current.st_dev, current.st_ino, current.st_size, current.st_mtime_ns) == (
                self.device,
                self.inode,
                self.size,
                self.mtime_ns,
            )
        except OSError:
            return False


def stat_file(path: Path) -> FileIdentity:
    try:
        st = path.stat()
        if not stat.S_ISREG(st.st_mode):
            raise PreflightError("identity_not_regular_file")
        return FileIdentity(
            str(path.resolve()),
            "",
            st.st_size,
            st.st_dev,
            st.st_ino,
            st.st_mtime_ns,
        )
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
        result = FileIdentity(
            str(path.resolve()),
            digest,
            after.st_size,
            after.st_dev,
            after.st_ino,
            after.st_mtime_ns,
        )
        if (before.st_size, before.st_mtime_ns, before.st_ino) != (
            after.st_size,
            after.st_mtime_ns,
            after.st_ino,
        ) or not result.unchanged():
            raise PreflightError("identity_file_changed_during_hash")
        if expected is not None and digest != expected:
            raise PreflightError("identity_hash_mismatch")
        return result
    except OSError as exc:
        raise PreflightError("identity_file_unreadable") from exc


_HASH_CACHE: dict[tuple[int, str, int, int, int, int, int], FileIdentity] = {}


def cached_hash_file(path: Path, expected: str | None = None) -> FileIdentity:
    """Reuse SHA-256 across checks within one process when file stat metadata is unchanged."""
    target = Path(path)
    try:
        resolved = str(target.resolve())
        st = target.stat()
    except OSError as exc:
        raise PreflightError("identity_file_unreadable") from exc
    if not stat.S_ISREG(st.st_mode):
        raise PreflightError("identity_not_regular_file")
    key = (
        (id(hash_file), resolved, st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns)
        if st.st_ino != 0
        else None
    )
    cached = _HASH_CACHE.get(key) if key is not None else None
    if cached is not None and cached.unchanged():
        if expected is not None and cached.sha256 != expected:
            raise PreflightError("identity_hash_mismatch")
        return cached
    computed = hash_file(target, expected)
    if key is None:
        return computed
    try:
        after = target.stat()
    except OSError:
        return computed
    after_key = (
        id(hash_file),
        resolved,
        after.st_dev,
        after.st_ino,
        after.st_size,
        after.st_mtime_ns,
        after.st_ctime_ns,
    )
    if after_key == key:
        _HASH_CACHE.pop(key, None)
        _HASH_CACHE[key] = computed
        while len(_HASH_CACHE) > 64:
            _HASH_CACHE.pop(next(iter(_HASH_CACHE)))
    return computed


def process_start_ticks(pid: int, proc_root: Path = Path("/proc")) -> int:
    if platform.system() == "Darwin" and proc_root == Path("/proc"):
        from inferyard.platforms.macos_identity import process_start_ticks as macos_start

        return macos_start(pid)
    if os.name == "nt" and proc_root == Path("/proc"):
        from inferyard.platforms.windows_identity import process_start_ticks as windows_start

        return windows_start(pid)
    try:
        fields = (proc_root / str(pid) / "stat").read_text().rsplit(")", 1)[1].split()
        return int(fields[19])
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
        addresses = {
            item[4][0] for item in socket.getaddrinfo("localhost", port, type=socket.SOCK_STREAM)
        }
        if not addresses or (
            check and any(not ipaddress.ip_address(a).is_loopback for a in addresses)
        ):
            raise PreflightError("localhost_resolved_outside_loopback")
        address = "127.0.0.1" if "127.0.0.1" in addresses else sorted(addresses)[0]
    else:
        address = parsed.hostname
    host = f"[{address}]" if ":" in address else address
    return f"{parsed.scheme}://{host}:{port}", address, port


def _socket_address(encoded: str, ipv6: bool) -> str:
    raw = bytes.fromhex(encoded)
    if ipv6:
        raw = b"".join(raw[i : i + 4][::-1] for i in range(0, 16, 4))
    else:
        raw = raw[::-1]
    return str(ipaddress.ip_address(raw))


def _linux_table_inodes(
    table: Path, table_v6: bool, allowed: tuple[str, ...], port: int
) -> list[str]:
    matches: list[str] = []
    for line in table.read_text().splitlines()[1:]:
        fields = line.split()
        encoded, encoded_port = fields[1].split(":")
        if (
            fields[3] == "0A"
            and int(encoded_port, 16) == port
            and _socket_address(encoded, table_v6) in allowed
        ):
            matches.append(fields[9])
    return matches


def _linux_listener_inodes(pid: int, address: str, port: int, proc_root: Path) -> list[str]:
    net_dir = proc_root / str(pid) / "net"
    if ":" in address:
        return _linux_table_inodes(net_dir / "tcp6", True, (address, "::"), port)
    # Check IPv4 first; if any IPv4 listener exists on this port, an IPv6 [::] socket cannot
    # accept IPv4 traffic for it and must not satisfy an IPv4 endpoint check.
    v4 = _linux_table_inodes(net_dir / "tcp", False, (address, "0.0.0.0"), port)
    if v4:
        return v4
    v4_mapped = str(ipaddress.IPv6Address(f"::ffff:{address}"))
    try:
        return _linux_table_inodes(net_dir / "tcp6", True, ("::", v4_mapped), port)
    except FileNotFoundError:
        return []


def verify_listener(pid: int, address: str, port: int, proc_root: Path = Path("/proc")) -> str:
    if platform.system() == "Darwin" and proc_root == Path("/proc"):
        from inferyard.platforms.macos_identity import verify_listener as macos_listener

        return macos_listener(pid, address, port)
    if os.name == "nt" and proc_root == Path("/proc"):
        from inferyard.platforms.windows_identity import verify_listener as windows_listener

        return windows_listener(pid, address, port)
    try:
        owned = {
            target[8:-1]
            for entry in (proc_root / str(pid) / "fd").iterdir()
            if (target := os.readlink(entry)).startswith("socket:[")
        }
        matches = _linux_listener_inodes(pid, address, port, proc_root)
        if matches and all(inode in owned for inode in matches):
            return matches[0]
    except (OSError, ValueError, IndexError) as exc:
        raise PreflightError("listener_identity_unavailable") from exc
    raise PreflightError("endpoint_pid_mismatch")


def sanitized_arguments(arguments: list[str]) -> list[str]:
    result = []
    skip = False
    for argument in arguments:
        if skip:
            skip = False
            continue
        option = argument.split("=", 1)[0]
        if option in ("--api-key", "--api-key-file", "--password", "--token", "-hft", "--hf-token"):
            skip = "=" not in argument
            continue
        result.append(argument)
    return result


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
    if platform.system() == "Darwin" and proc_root == Path("/proc"):
        from inferyard.platforms.macos_identity import verify_process as macos_process

        return macos_process(config, model, engine, address, port, bound_files=bound_files)
    if os.name == "nt" and proc_root == Path("/proc"):
        from inferyard.platforms.windows_identity import verify_process as windows_process

        return windows_process(config, model, engine, address, port)
    pid = config["endpoint"]["server_pid"]
    expected_start = config["endpoint"]["process_start_ticks"]
    if process_start_ticks(pid, proc_root) != expected_start:
        raise PreflightError("service_process_identity_changed")
    directory = proc_root / str(pid)
    try:
        actual_exe = (directory / "exe").stat()
        if (actual_exe.st_dev, actual_exe.st_ino) != (engine.device, engine.inode):
            raise PreflightError("service_binary_mismatch")
        args = (directory / "cmdline").read_bytes().decode("utf-8").rstrip("\0").split("\0")[1:]
        if sanitized_arguments(args) != config["engine"]["startup_args"]:
            raise PreflightError("service_startup_arguments_mismatch")
        if config["engine"].get("slots_debug") is True:
            values = [
                item.partition(b"=")[2]
                for item in (directory / "environ").read_bytes().split(b"\0")
                if item.partition(b"=")[0] == b"LLAMA_SERVER_SLOTS_DEBUG"
            ]
            if values != [b"1"]:
                raise PreflightError("service_slots_debug_environment_mismatch")
        model_path = model_argument(args)
        if model_path is None:
            raise PreflightError("service_model_mapping_unverified")
        candidate = Path(model_path)
        if not candidate.is_absolute():
            candidate = directory / "cwd" / candidate
        actual_model = candidate.stat()
        if (actual_model.st_dev, actual_model.st_ino) != (model.device, model.inode):
            raise PreflightError("service_model_argument_mismatch")
        inode = verify_listener(pid, address, port, proc_root)
        if process_start_ticks(pid, proc_root) != expected_start:
            raise PreflightError("service_process_identity_changed")
        return {
            "pid": pid,
            "start_ticks": expected_start,
            "listener_inode": inode,
            "binary": "verified",
            "model_mapping": "not_observed",
            "model_binding": "verified_startup_file_inode",
            "endpoint": "verified",
            "startup_args": sanitized_arguments(args),
        }
    except (OSError, UnicodeError, ValueError, IndexError) as exc:
        raise PreflightError("service_identity_unreadable") from exc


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


def static_preflight(
    config: dict, *, diagnostic=False, environment_policy=None
) -> tuple[dict, list[FileIdentity]]:
    system, backend = platform.system(), config["engine"].get("backend", "cpu")
    if system not in ("Linux", "Windows", "Darwin"):
        raise PreflightError("unsupported_platform")
    if (backend == "metal" and system != "Darwin") or (
        backend in ("cuda", "hip") and system == "Darwin"
    ):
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
        manifest_raw = config["engine"].get("runtime_library_manifest")
        if manifest_raw:
            manifest_path = Path(manifest_raw)
            try:
                manifest = strict_json_loads(manifest_path.read_text())
                if not isinstance(manifest, dict) or not manifest:
                    raise PreflightError("invalid_library_manifest")
                engine_bin = Path(config["engine"]["binary_path"])
                for filename, digest in manifest.items():
                    if (
                        Path(filename).name != filename
                        or not isinstance(digest, str)
                        or len(digest) != 64
                    ):
                        raise PreflightError("invalid_library_manifest")
                    lib_path = engine_bin.parent / filename
                    if lib_path.resolve() == Path(identities[1].path):
                        if digest != identities[1].sha256:
                            raise PreflightError("identity_hash_mismatch")
                        continue
                    identities.append(stat_file(lib_path))
            except (OSError, ContractError) as exc:
                raise PreflightError("library_manifest_unreadable") from exc
    if not is_local(config):
        process = verify_process(
            config, identities[0], identities[1], address, port, bound_files=identities
        )
    environment = environment_snapshot()
    if backend == "metal":
        from inferyard.platforms.macos_identity import metal_capability

        environment.update(metal_capability())
    gpu = None
    if config["engine"].get("backend", "cpu") == "cuda":
        from inferyard.platforms.device_preflight import nvidia_snapshot

        gpu = nvidia_snapshot()
        if gpu["status"] != "observed":
            raise PreflightError("cuda_device_unavailable")
        environment["gpu"] = {"backend": "cuda", "source": "nvidia-smi", "devices": gpu["devices"]}
    elif backend == "hip":
        from inferyard.platforms.device_gpu import amd_linux_snapshot, amd_windows_snapshot

        gpu = amd_windows_snapshot() if system == "Windows" else amd_linux_snapshot()
        if gpu["status"] != "observed":
            raise PreflightError("hip_device_unavailable")
        environment["gpu"] = {
            "backend": "hip",
            "source": gpu.get("source") or "rocm",
            "devices": gpu["devices"],
        }
    root = Path(config["output"]["root"])
    ancestor = root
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
