"""HTTP readiness probing, process-tree memory sampling, and argv rewriting for node services."""

from __future__ import annotations

import asyncio
import json
import os
import shutil
import socket
import subprocess
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Callable
from urllib.parse import urlsplit

import psutil

from inferyard.errors import PreflightError
from inferyard.node.service_args import merge_extra_service_flags, replace_or_append_flag
from inferyard.platforms.identity import process_start_ticks

MEMORY_DELTA_THRESHOLD = 16 * 1024 * 1024  # 16 MiB
DEFAULT_READY_TIMEOUT = 180.0
DEFAULT_PROBE_INTERVAL = 0.25
DEFAULT_MEMORY_INTERVAL = 3.0

_IPV4_LOOPBACK_HOSTS = {"127.0.0.1"}
_FORBIDDEN_CREDENTIAL_FLAGS = {
    "--api-key", "--api_key", "--api-key-file", "-k", "--password",
    "--token", "--auth-token", "--bearer-token", "-hft", "--hf-token",
}
_FORBIDDEN_PORT_FLAGS = {"--port", "-p", "-c", "--ctx-size", "--context-length", "--max-model-len"}
_NO_PROXY_OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def is_port_available(port: int, *, lan_access: bool = False) -> bool:
    """Return True if the port can be bound on loopback (and wildcard when lan_access=True)."""
    hosts = ("127.0.0.1", "0.0.0.0") if lan_access else ("127.0.0.1",)
    for host in hosts:
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
            try:
                listener.bind((host, port))
            except OSError:
                return False
    return True


def allocate_port(start: int = 48857, *, reserved=(), lan_access: bool = False) -> int:
    for port in range(start, 65536):
        if port not in reserved and is_port_available(port, lan_access=lan_access):
            return port
    raise OSError("no free loopback port")


def log_tail(path: Path, limit: int = 65536) -> str:
    try:
        with path.open("rb") as stream:
            stream.seek(0, os.SEEK_END)
            size = stream.tell()
            stream.seek(max(0, size - limit))
            return stream.read().decode("utf-8", errors="replace").replace("\r\n", "\n")
    except FileNotFoundError:
        return ""


def log_lines(path: Path) -> list[str]:
    return log_tail(path).splitlines()[-80:]


def _postorder(process: psutil.Process) -> list[psutil.Process]:
    result = []
    try:
        children = process.children(recursive=False)
    except psutil.Error:
        return result
    for child in children:
        result.extend(_postorder(child))
    result.append(process)
    return result


def _await_exit(procs: list, timeout: float) -> list:
    """等待退出并返回超时仍存活者；本进程直接子进程只轮询，绝不 wait() 抢走 asyncio 的 reap。"""
    own, pending, others = os.name != "nt", [], []
    for proc in procs:
        try:
            (pending if own and proc.ppid() == os.getpid() else others).append(proc)
        except psutil.Error: pass
    if others:
        pending += psutil.wait_procs(others, timeout=timeout)[1]
    deadline = time.monotonic() + timeout
    while pending and time.monotonic() < deadline:
        time.sleep(0.02)
        for proc in pending[:]:
            try:
                if not proc.is_running() or proc.status() == psutil.STATUS_ZOMBIE:
                    pending.remove(proc)
            except psutil.Error:
                pending.remove(proc)
    return pending


def terminate_tree(pid: int, start_ticks: int, *, graceful_timeout: float = 5) -> str | None:
    """Terminate only the verified root, then ensure all descendants are also terminated."""
    try:
        root = psutil.Process(pid)
        if process_start_ticks(pid) != start_ticks:
            return "process_identity_mismatch"
    except (psutil.NoSuchProcess, OSError):
        return None
    snapshot = _postorder(root)
    forced_reason = None
    try:
        root.terminate()
        forced_reason = "graceful_stop_timeout" if _await_exit([root], graceful_timeout) else None
    except psutil.NoSuchProcess:
        pass
    # Collect any surviving descendants even if root exited gracefully.
    targets: dict[int, psutil.Process] = {p.pid: p for p in snapshot}
    for proc in _postorder(root):
        targets[proc.pid] = proc
    survivors = []
    for proc in targets.values():
        try:
            if not proc.is_running():
                continue
            if proc.pid == pid and process_start_ticks(pid) != start_ticks:
                continue
            survivors.append(proc)
        except (psutil.NoSuchProcess, OSError, PreflightError):
            continue
    if survivors:
        for proc in survivors:
            try:
                proc.kill() if forced_reason else proc.terminate()
            except (psutil.NoSuchProcess, OSError):
                continue
        for proc in _await_exit(survivors, 2 if forced_reason else 1):
            try:
                proc.kill()
            except (psutil.NoSuchProcess, OSError):
                pass
    return forced_reason


def _is_ipv4_loopback_host(host: str) -> bool:
    return host.strip().lower().strip("[]") in _IPV4_LOOPBACK_HOSTS


def _has_embedded_url_credentials(arg: str) -> bool:
    candidates = [arg]
    if "=" in arg:
        candidates.append(arg.split("=", 1)[1])
    for cand in candidates:
        if "://" not in cand:
            continue
        parsed = urlsplit(cand)
        if parsed.username or parsed.password:
            return True
    return False


def _validate_host_args(args: list[str], *, lan_access: bool) -> None:
    if lan_access:
        return
    i = 0
    while i < len(args):
        token = args[i]
        if token in ("--host", "-H"):
            if i + 1 >= len(args) or not _is_ipv4_loopback_host(args[i + 1]):
                raise ValueError("engine_host_not_loopback")
            i += 2
            continue
        if token.startswith("--host=") or token.startswith("-H="):
            if not _is_ipv4_loopback_host(token.split("=", 1)[1]):
                raise ValueError("engine_host_not_loopback")
        i += 1


def _is_credential_arg(val: str) -> bool:
    key, _, eq_val = val.lower().partition("=")
    return (
        key in _FORBIDDEN_CREDENTIAL_FLAGS
        or key.startswith("sk-")
        or eq_val.startswith("sk-")
        or _has_embedded_url_credentials(val)
    )


def display_command(argv: list[str]) -> list[str] | None:
    """The launch argv safe to publish, or None when any argument carries or may carry a credential."""
    try:
        return None if any(_is_credential_arg(a) for a in argv) else list(argv)
    except ValueError:
        return None


def sanitize_extra_args(raw: object, *, lan_access: bool) -> list[str]:
    """Validate and normalize user-supplied extra engine arguments."""
    if raw is None:
        return []
    if not isinstance(raw, list) or len(raw) > 32:
        raise ValueError("invalid_extra_args")
    cleaned: list[str] = []
    for item in raw:
        if not isinstance(item, str):
            raise ValueError("invalid_extra_args")
        val = item.strip()
        if not val or any(ch in val for ch in ("\x00", "\r", "\n")):
            raise ValueError("invalid_extra_args")
        if _is_credential_arg(val):
            raise ValueError("engine_credentials_forbidden")
        if val.lower().partition("=")[0] in _FORBIDDEN_PORT_FLAGS:
            raise ValueError("invalid_extra_args")
        cleaned.append(val)
    _validate_host_args(cleaned, lan_access=lan_access)
    return cleaned


def _rewrite_polystrata_lan_config(argv: list[str], service_dir: Path, target_host: str) -> list[str]:
    rest = argv[1:]
    for idx, token in enumerate(rest):
        inline = token.startswith("--config=")
        if not inline and token != "--config":
            continue
        src_raw = token.split("=", 1)[1] if inline else (rest[idx + 1] if idx + 1 < len(rest) else "")
        src_path = Path(src_raw.strip())
        if not src_raw.strip() or not src_path.is_file():
            return argv
        doc = json.loads(src_path.read_text(encoding="utf-8"))
        if not isinstance(doc, dict):
            return argv
        doc["host"] = target_host
        dst = service_dir / "polystrata-lan-config.json"
        dst.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
        new_rest = list(rest)
        if inline:
            new_rest[idx] = f"--config={dst}"
        else:
            new_rest[idx + 1] = str(dst)
        return [argv[0], *new_rest]
    return argv


def apply_service_params(
    argv: list[str],
    *,
    family: str,
    lan_access: bool,
    gpu_layers: int | None,
    threads: int | None,
    extra_args: list[str],
    port: int,
    service_dir: Path,
) -> tuple[list[str], str]:
    """Apply validated runtime parameters to argv and compute the advertised endpoint URL."""
    if not isinstance(lan_access, bool):
        raise ValueError("invalid_lan_access")
    if gpu_layers is not None and (type(gpu_layers) is not int or gpu_layers < -1):
        raise ValueError("invalid_gpu_layers")
    if threads is not None and (type(threads) is not int or threads <= 0):
        raise ValueError("invalid_threads")

    updated = list(argv)
    fam = (family or "").strip().lower()
    if fam in ("", "llama-cpp"):
        if gpu_layers is not None:
            updated = replace_or_append_flag(
                updated, ("--n-gpu-layers", "-ngl"), "--n-gpu-layers", str(gpu_layers)
            )
        if threads is not None:
            updated = replace_or_append_flag(
                updated, ("--threads", "-t"), "--threads", str(threads)
            )
    if extra_args:
        updated = merge_extra_service_flags(fam, updated, extra_args)

    if lan_access:
        target_host = "0.0.0.0"
        if fam == "polystrata":
            updated = _rewrite_polystrata_lan_config(updated, service_dir, target_host)
            if any(
                tok in ("--host", "-H") or tok.startswith("--host=") or tok.startswith("-H=")
                for tok in updated[1:]
            ):
                updated = replace_or_append_flag(updated, ("--host", "-H"), "--host", target_host)
        else:
            updated = replace_or_append_flag(updated, ("--host", "-H"), "--host", target_host)
        return updated, f"http://0.0.0.0:{port}"

    _validate_host_args(updated[1:], lan_access=False)
    return updated, f"http://127.0.0.1:{port}"


def _extract_served_model(raw: bytes) -> str:
    try:
        payload = json.loads(raw.decode("utf-8", errors="replace"))
    except ValueError:
        return ""
    if not isinstance(payload, dict):
        return ""
    data = payload.get("data")
    if not isinstance(data, list) or not data:
        return ""
    first = data[0]
    if isinstance(first, dict) and isinstance(first.get("id"), str):
        return first["id"].strip()
    return ""


def _http_get(url: str, timeout: float) -> tuple[int, bytes]:
    req = urllib.request.Request(url, method="GET")
    try:
        with _NO_PROXY_OPENER.open(req, timeout=timeout) as resp:
            return int(resp.status), resp.read(65536)
    except urllib.error.HTTPError as exc:
        try:
            body = exc.read(65536)
        except OSError:
            body = b""
        return int(exc.code), body
    except (OSError, urllib.error.URLError, TimeoutError):
        return 0, b""


def probe_served_model_once(port: int, *, timeout: float = 1.5) -> str:
    """Query loopback /v1/models once to resolve served_model if available."""
    status, body = _http_get(f"http://127.0.0.1:{port}/v1/models", timeout)
    return _extract_served_model(body) if status == 200 else ""


def probe_service_once(port: int, *, timeout: float = 1.5) -> tuple[bool, str]:
    """Probe loopback /health and /v1/models once; returns (ready, served_model)."""
    base = f"http://127.0.0.1:{port}"
    status, _ = _http_get(f"{base}/health", timeout)
    if status == 200:
        return True, probe_served_model_once(port, timeout=timeout)
    if status in (404, 405):
        m_status, m_body = _http_get(f"{base}/v1/models", timeout)
        if m_status == 200:
            return True, _extract_served_model(m_body)
    return False, ""


async def wait_for_service_ready(
    port: int,
    *,
    is_alive: Callable[[], bool],
    timeout: float = DEFAULT_READY_TIMEOUT,
    interval: float = DEFAULT_PROBE_INTERVAL,
) -> tuple[bool, str, str]:
    """Poll loopback HTTP readiness with fast exponential backoff until ready, exited, or timed out."""
    deadline = time.monotonic() + max(timeout, 0.05)
    backoff = (0.005, 0.01, 0.025, 0.05, 0.2)
    attempt = 0
    while True:
        if not is_alive():
            return False, "", "exited"
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return False, "", "timeout"
        ready, served_model = await asyncio.to_thread(
            probe_service_once, port, timeout=min(1.5, max(remaining, 0.1))
        )
        if ready:
            return True, served_model, ""
        if not is_alive():
            return False, "", "exited"
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return False, "", "timeout"
        step = min(backoff[min(attempt, len(backoff) - 1)], interval)
        attempt += 1
        await asyncio.sleep(min(step, remaining))


def _sample_nvidia_vram_bytes(pids: set[int]) -> int:
    if not pids or not shutil.which("nvidia-smi"):
        return 0
    try:
        proc = subprocess.run(
            ["nvidia-smi", "--query-compute-apps=pid,used_memory", "--format=csv,noheader,nounits"],
            capture_output=True, text=True, timeout=1.5, check=False,
        )
    except (OSError, subprocess.SubprocessError):
        return 0
    if proc.returncode != 0:
        return 0
    total = 0
    for line in proc.stdout.splitlines():
        parts = [p.strip() for p in line.split(",")]
        if len(parts) != 2:
            continue
        try:
            pid_val, mib_val = int(parts[0]), float(parts[1])
        except ValueError:
            continue
        if pid_val in pids and mib_val > 0:
            total += int(mib_val * 1024 * 1024)
    return total


def sample_process_tree_memory(
    pid: int, start_ticks: int, *, include_vram: bool = True
) -> int | None:
    """Return total RSS (+ discrete GPU VRAM when include_vram=True) for the verified process tree."""
    if type(pid) is not int or type(start_ticks) is not int:
        return None
    try:
        if process_start_ticks(pid) != start_ticks:
            return None
        root = psutil.Process(pid)
        procs = [root, *root.children(recursive=True)]
    except (psutil.Error, OSError, PreflightError):
        return None
    total = 0
    measured = False
    pids: set[int] = set()
    for proc in procs:
        try:
            total += int(proc.memory_info().rss)
            measured = True
            pids.add(proc.pid)
        except (psutil.Error, OSError):
            continue
    if not measured:
        return None
    return total + (_sample_nvidia_vram_bytes(pids) if include_vram else 0)


def find_binary_runtime_receipt(engine_binary: Path) -> Path | None:
    candidates = [engine_binary.parent / "runtime-receipt.json"]
    if engine_binary.parent.name == "engine":
        candidates.append(engine_binary.parent.parent / "runtime-receipt.json")
    return next((cand for cand in candidates if cand.is_file()), None)


def resolve_engine_dir_binary(engine_dir: Path) -> Path | None:
    prepare_record = engine_dir / "engine-prepare.json"
    if prepare_record.is_file():
        try:
            recorded = json.loads(prepare_record.read_text(encoding="utf-8")).get("engine")
            if isinstance(recorded, str) and recorded:
                candidate = Path(recorded)
                if candidate.is_file():
                    return candidate
        except (OSError, ValueError):
            pass
    exe_names = (
        ("llama-server.exe", "llama-server")
        if os.name == "nt"
        else ("llama-server", "llama-server.exe")
    )
    return next(
        (
            cand
            for sub in ("engine", "")
            for name in exe_names
            if (cand := (engine_dir / sub / name if sub else engine_dir / name)).is_file()
        ),
        None,
    )


def prepare_service_plan(params: dict, service_dir: Path, port: int) -> dict:
    from inferyard.application.types import CommandRequest
    from inferyard.config.serve_plan import prepare

    explicit_inst, explicit_rec = params.get("installation"), params.get("runtime_receipt")
    engine = explicit_inst or params.get("engine_path") or params.get("engine")
    engine_path = Path(engine) if engine else None
    installation, runtime_receipt = None, (Path(explicit_rec) if explicit_rec else None)
    if engine_path is not None:
        if explicit_inst or engine_path.name == "installation.json":
            installation = engine_path
        elif engine_path.is_dir():
            if (engine_path / "installation.json").is_file():
                installation = engine_path
            elif runtime_receipt is None and (engine_path / "runtime-receipt.json").is_file():
                runtime_receipt, engine_path = engine_path / "runtime-receipt.json", None
            elif (resolved := resolve_engine_dir_binary(engine_path)) is not None:
                engine_path = resolved
            else:
                installation = engine_path
        elif runtime_receipt is None and engine_path.is_file():
            if (found := find_binary_runtime_receipt(engine_path)) is not None:
                runtime_receipt, engine_path = found, None
    ctx = params.get("context_size")
    return prepare(CommandRequest(
        "serve prepare",
        model_path=Path(params.get("model_path") or params["model"]),
        installation=installation,
        engine_path=None if installation is not None else engine_path,
        runtime_receipt=runtime_receipt,
        context_size=8192 if ctx is None else ctx,
        port=port,
        out=service_dir,
    ))
