"""Read-only identities and scoped resources for diagnostic engine comparisons."""

import hashlib
import os
import platform
import re
import stat
import uuid
from pathlib import Path

from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.engine_fit_observer_io import (
    build_resource_snapshot, format_service_binding,
)
from inferyard.platforms.identity import (
    _linux_listener_inodes, _linux_owned_socket_inodes, memory_available, process_start_ticks,
    service_origin, verify_listener,
)

_SAMPLED_HASH_THRESHOLD = 4 * 1024 * 1024
_SAMPLED_CHUNK_BYTES = 1024 * 1024
_LINUX_SCOPE = {
    "processes": "bound_pid_and_observed_live_descendants_via_proc_task_children",
    "rss": "/proc/PID/stat:rss_pages; summed_shared_pages_may_be_counted_more_than_once",
    "cpu": "/proc/PID/stat:utime+stime; cumulative_live_processes_excludes_exited_children",
    "memory_available": "/proc/meminfo:MemAvailable; host_not_model_attribution",
}


def file_stamp(value):
    return (value.st_dev, value.st_ino, value.st_mode, value.st_size, value.st_mtime_ns, value.st_ctime_ns)


def _read_exact(stream, length: int) -> bytes:
    chunks, remaining = [], length
    while remaining > 0 and (piece := stream.read(remaining)):
        chunks.append(piece)
        remaining -= len(piece)
    return b"".join(chunks)


def bounded_stream_sha256(stream, size: int) -> str:
    if size <= _SAMPLED_HASH_THRESHOLD:
        return hashlib.file_digest(stream, "sha256").hexdigest()
    hasher = hashlib.sha256(b"inferyard-sampled-sha256.v1\0")
    hasher.update(size.to_bytes(8, "little", signed=False))
    for offset in (0, max(0, size // 2 - _SAMPLED_CHUNK_BYTES // 2), max(0, size - _SAMPLED_CHUNK_BYTES)):
        stream.seek(offset)
        chunk = _read_exact(stream, _SAMPLED_CHUNK_BYTES)
        if len(chunk) != _SAMPLED_CHUNK_BYTES:
            raise PreflightError("engine_fit_file_changed")
        hasher.update(chunk)
    return hasher.hexdigest()


def stable_file_digest(path):
    if os.name == "nt":
        from inferyard.platforms.engine_fit_windows import file_hash

        return file_hash(path)
    before, link = path.stat(), path.lstat()
    if not stat.S_ISREG(before.st_mode):
        raise PreflightError("engine_fit_not_regular_file")
    descriptor = os.open(path, os.O_RDONLY | getattr(os, "O_NONBLOCK", 0))
    with os.fdopen(descriptor, "rb") as stream:
        expected = file_stamp(before)
        if file_stamp(os.fstat(stream.fileno())) != expected:
            raise PreflightError("engine_fit_file_changed")
        digest = bounded_stream_sha256(stream, before.st_size)
        if file_stamp(os.fstat(stream.fileno())) != expected:
            raise PreflightError("engine_fit_file_changed")
    if file_stamp(path.stat()) != expected or file_stamp(path.lstat()) != file_stamp(link):
        raise PreflightError("engine_fit_file_changed")
    return digest, before.st_size


def _inventory(root):
    result, pending, visited = {}, [root], set()
    while pending:
        directory = pending.pop()
        dir_stat = directory.stat()
        dir_key = (dir_stat.st_dev, dir_stat.st_ino)
        if dir_key in visited:
            continue
        visited.add(dir_key)
        result[directory.relative_to(root).as_posix()] = (file_stamp(directory.lstat()), file_stamp(dir_stat))
        for entry in sorted(directory.iterdir()):
            link, target = entry.lstat(), entry.stat()
            if stat.S_ISDIR(target.st_mode):
                pending.append(entry)
            elif stat.S_ISREG(target.st_mode):
                result[entry.relative_to(root).as_posix()] = (file_stamp(link), file_stamp(target))
            else:
                raise PreflightError("engine_fit_not_regular_file")
    return result


def model_manifest(path: Path, *, definition=None) -> dict:
    """Record a stable directory stat snapshot without reading or hashing weight files."""
    try:
        root = Path(path).resolve(strict=True)
        if not root.is_dir():
            raise PreflightError("engine_fit_model_directory_required")
        asset_inventory = None
        if definition is not None:
            from inferyard.platforms.model_assets import DEFINITION, inventory as asset_inventory

            if definition != DEFINITION:
                raise PreflightError("engine_fit_model_definition_unknown")
            before = asset_inventory(root)
        else:
            before = _inventory(root)
        files = [
            {"path": rel, "size": target[3], "mtime_ns": target[4]}
            for rel, (_, target) in sorted(before.items())
            if stat.S_ISREG(target[2])
        ]
        if not files:
            raise PreflightError("engine_fit_model_directory_empty")
        after = (
            asset_inventory(root, frozen_paths=before)
            if asset_inventory is not None
            else _inventory(root)
        )
        if before != after:
            raise PreflightError("engine_fit_model_changed_during_stat")
        return {**({"definition": definition} if definition else {}), "path": str(root), "files": files}
    except PreflightError:
        raise
    except (OSError, ValueError, RuntimeError) as exc:
        raise PreflightError("engine_fit_model_unreadable") from exc


def _machine_identity(system):
    if system == "Linux":
        for path in ("/etc/machine-id", "/var/lib/dbus/machine-id"):
            try:
                value = Path(path).read_text().strip()
                if re.fullmatch(r"[0-9a-fA-F]{32}", value) and int(value, 16):
                    return value.lower(), path
            except OSError, UnicodeError:
                pass
    elif system == "Darwin":
        from inferyard.platforms.macos_native import query

        output = query(["/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice"]) or ""
        if match := re.search(r'"IOPlatformUUID"\s*=\s*"([0-9A-Fa-f-]+)"', output):
            try:
                if (ident := uuid.UUID(match[1])).int:
                    return str(ident), "IOPlatformExpertDevice:IOPlatformUUID"
            except ValueError:
                pass
    elif system == "Windows":
        import winreg

        try:
            with winreg.OpenKey(
                winreg.HKEY_LOCAL_MACHINE, r"SOFTWARE\Microsoft\Cryptography", 0,
                winreg.KEY_READ | winreg.KEY_WOW64_64KEY,
            ) as key:
                if (ident := uuid.UUID(winreg.QueryValueEx(key, "MachineGuid")[0])).int:
                    return str(ident), "Windows_registry:MachineGuid"
        except OSError, ValueError:
            pass
    raise PreflightError("engine_fit_host_identity_unavailable")


def host_identity() -> dict:
    """Use OS machine identity and stable hardware, never hostname alone."""
    from inferyard.platforms.device_host import snapshot

    system = platform.system()
    ident, source = _machine_identity(system)
    if system == "Darwin":
        from inferyard.platforms.macos_native import sysctl_text

        try:
            hardware = {
                "cpu_model": sysctl_text("machdep.cpu.brand_string"),
                "logical_cpus": int(sysctl_text("hw.logicalcpu") or "0"),
                "memory_total_bytes": int(sysctl_text("hw.memsize") or "0"),
            }
        except ValueError as exc:
            raise PreflightError("engine_fit_host_hardware_unavailable") from exc
    else:
        hardware = snapshot(system)
    result = {"platform": system, "architecture": platform.machine(), "identity_source": source}
    for field in ("cpu_model", "logical_cpus", "memory_total_bytes"):
        if not (val := hardware.get(field)):
            raise PreflightError("engine_fit_host_hardware_unavailable")
        result[field] = val
    result["sha256"] = hashlib.sha256(json_bytes({**result, "machine_id": ident})).hexdigest()
    return result


def _linux(proc_root):
    if platform.system() != "Linux" and proc_root == Path("/proc"):
        raise PreflightError("engine_fit_live_requires_linux")


def _arguments(directory):
    raw = (directory / "cmdline").read_bytes()
    if not raw.endswith(b"\0") or not raw[:-1]:
        raise PreflightError("engine_fit_arguments_unavailable")
    return raw, [os.fsdecode(part) for part in raw[:-1].split(b"\0")]


def _vllm_serve_model(remaining):
    if not remaining or remaining[0].startswith("-") or any(item.split("=", 1)[0] == "--model" for item in remaining[1:]):
        raise PreflightError("engine_fit_model_argument_ambiguous")
    return remaining[0]


def _startup_model(engine, arguments):
    from inferyard.platforms.engine_fit_entrypoints import _options, skip_python_flags

    if engine != "vllm":
        raise PreflightError("engine_fit_invalid_service")
    cursor = skip_python_flags(arguments, start=1)
    if len(arguments) > 2 and arguments[1] == "serve":
        return _vllm_serve_model(arguments[2:])
    if len(arguments) > cursor + 2 and Path(arguments[cursor]).name == "vllm" and arguments[cursor + 1] == "serve":
        return _vllm_serve_model(arguments[cursor + 2 :])
    if cursor == 0 or arguments[cursor : cursor + 2] != ["-m", "vllm.entrypoints.openai.api_server"]:
        raise PreflightError("engine_fit_startup_entrypoint_unverified")
    return _options(arguments[cursor + 2 :], model_options={"--model"})


def _listener(pid, address, port, proc_root):
    inode = verify_listener(pid, address, port, proc_root)
    owned = _linux_owned_socket_inodes(pid, proc_root)
    matches = _linux_listener_inodes(pid, address, port, proc_root)
    if not matches or inode not in matches or any(m not in owned for m in matches):
        raise PreflightError("engine_fit_listener_ambiguous_or_changed")
    return inode


def bind_service(
    engine, model_path, pid, url, *, proc_root=Path("/proc"), lms_path=None, models_root=None, served_model=None
) -> dict:
    """Bind a same-user native listener to an explicit supported startup entrypoint."""
    if proc_root == Path("/proc") and platform.system() in ("Windows", "Darwin"):
        if platform.system() == "Windows":
            from inferyard.platforms.engine_fit_windows import bind_service as delegate
        else:
            from inferyard.platforms.engine_fit_macos import bind_service as delegate
        return delegate(
            engine, model_path, pid, url, lms_path=lms_path, models_root=models_root, served_model=served_model
        )
    _linux(proc_root)
    if lms_path is not None or models_root is not None:
        raise PreflightError("engine_fit_lms_options_wrong_engine")
    if engine not in ("vllm", "llama-cpp") or type(pid) is not int or pid < 1:
        raise PreflightError("engine_fit_invalid_service")
    from inferyard.platforms.engine_fit_entrypoints import startup_binding, validate_model

    try:
        origin, address, port = service_origin(url)
        directory = proc_root / str(pid)
        if directory.stat().st_uid != os.getuid():
            raise PreflightError("engine_fit_service_user_mismatch")
        ticks = process_start_ticks(pid, proc_root)
        raw, arguments = _arguments(directory)
        startup_model, source, extras = startup_binding(
            engine, arguments, (directory / "exe").resolve(strict=True), (directory / "cwd").resolve(strict=True)
        )
        model = validate_model(startup_model, model_path, source)
        model_stat = model.stat()
        executable, _ = stable_file_digest(directory / "exe")
        listener = _listener(pid, address, port, proc_root)
        if process_start_ticks(pid, proc_root) != ticks or _arguments(directory)[0] != raw:
            raise PreflightError("engine_fit_service_identity_changed")
        return format_service_binding(
            pid=pid, start_ticks=ticks, origin=origin, address=address, port=port,
            executable_sha256=executable, raw_argv=raw, engine=engine, model=model,
            model_stat=model_stat, source=source, extras=extras, listener_inode=listener,
        )
    except (OSError, ValueError, IndexError, ContractError) as exc:
        raise PreflightError("engine_fit_service_identity_unavailable") from exc


def check_service(binding, *, proc_root=Path("/proc")) -> None:
    observer = binding.get("observer", {})
    current = bind_service(
        binding["model_binding"]["engine"], binding["model_binding"]["path"], binding["pid"], binding["origin"],
        proc_root=proc_root, lms_path=observer.get("path"), models_root=observer.get("models_root"),
        served_model=observer.get("instance_id"),
    )
    if current != binding:
        raise PreflightError("engine_fit_service_identity_changed")


def _process_row(pid, proc_root):
    fields = (proc_root / str(pid) / "stat").read_text().rsplit(")", 1)[1].split()
    row = {k: int(fields[i]) for k, i in (("ppid", 1), ("start", 19), ("user", 11), ("system", 12), ("rss", 21))}
    if min(row.values()) < 0 or fields[0] in ("Z", "X", "x"):
        raise PreflightError("engine_fit_process_counter_unavailable")
    return row


def _children(pid, proc_root):
    tasks = list((proc_root / str(pid) / "task").iterdir())
    if not tasks:
        raise PreflightError("engine_fit_process_tree_unavailable")
    return {
        int(v) for task in tasks if task.name.isdigit() for v in (task / "children").read_text().split()
    }


def _tree_counters(binding, proc_root):
    rows, children, pending = {}, {}, [(binding["pid"], None)]
    while pending:
        pid, parent = pending.pop()
        if pid in rows or len(rows) > 10000:
            raise PreflightError("engine_fit_process_tree_changed")
        row = _process_row(pid, proc_root)
        if (parent is None and row["start"] != binding["start_ticks"]) or (parent is not None and row["ppid"] != parent):
            raise PreflightError("engine_fit_service_identity_changed")
        rows[pid], children[pid] = row, _children(pid, proc_root)
        pending.extend((child, pid) for child in children[pid])
    for pid, row in rows.items():
        after = _process_row(pid, proc_root)
        if any(after[k] != row[k] for k in ("start", "ppid")) or _children(pid, proc_root) != children[pid]:
            raise PreflightError("engine_fit_process_tree_changed")
    return rows


def resource_snapshot(binding, *, proc_root=Path("/proc")) -> dict:
    if proc_root == Path("/proc") and platform.system() in ("Windows", "Darwin"):
        if platform.system() == "Windows":
            from inferyard.platforms.engine_fit_windows import resource_snapshot as delegate
        else:
            from inferyard.platforms.engine_fit_macos import resource_snapshot as delegate
        return delegate(binding)

    def _read_memory():
        _linux(proc_root)
        return memory_available(proc_root)

    def _read_tree():
        _linux(proc_root)
        rows = _tree_counters(binding, proc_root)
        tick_rate, page_size = os.sysconf("SC_CLK_TCK"), os.sysconf("SC_PAGE_SIZE")
        if min(tick_rate, page_size) <= 0:
            raise PreflightError("engine_fit_counter_scale_unavailable")
        return (
            sum(r["rss"] for r in rows.values()) * page_size,
            sum(r["user"] + r["system"] for r in rows.values()) / tick_rate, len(rows),
            {"clock_ticks_per_second": tick_rate, "page_size_bytes": page_size},
        )

    return build_resource_snapshot(
        _LINUX_SCOPE, _read_memory, _read_tree, tree_errors=(OSError, ValueError, IndexError, PreflightError)
    )
