"""Isolated process-group runner for PolyStrata setup.py (text and JSONL modes)."""

from __future__ import annotations

import codecs
from collections.abc import Callable
from contextlib import contextmanager
from dataclasses import dataclass
import os
from pathlib import Path
import queue
import signal
import subprocess
import sys
import threading
import time
from typing import IO, TYPE_CHECKING, Literal, TypedDict, Unpack

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

from inferyard._io import taskkill_tree
from inferyard.platforms.local_engines.detect_polystrata import resolve_polystrata_setup_script
from inferyard.provisioning.http_client import proxy_env_dict
from inferyard.provisioning.polystrata_archive import CONFIG_DIR_NAME, SETUP_LOG_NAME
from inferyard.provisioning.polystrata_preflight import sanitize_log_line
from inferyard.provisioning.polystrata_progress import parse_setup_jsonl_line, parse_setup_line
from inferyard.provisioning.preparation_io import PreparationError, classify_os_error, failure_details, linked
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = [
    "build_setup_command", "parse_setup_line", "run_jsonl_setup", "run_setup_process",
    "terminate_process_group",
]

_MAX_LOG_BYTES = 16 * 1024 * 1024
_TRUNCATED_NOTICE = "[log truncated at 16 MiB]\n"
_TRUNCATED_NOTICE_BYTES = len(_TRUNCATED_NOTICE.encode("utf-8"))
_MODELSCOPE_NO_PROXY_HOSTS = ("modelscope.cn", ".modelscope.cn")


def _merge_no_proxy(existing_upper: str | None, existing_lower: str | None, additions: tuple[str, ...]) -> str:
    active = existing_lower if existing_lower is not None else existing_upper
    if active is not None and active.strip() == "*":
        return "*"
    merged, seen = [], set()
    tokens = [
        tok for is_up, raw in ((True, existing_upper), (False, existing_lower))
        for part in (raw or "").split(",") if (tok := part.strip()) and not (is_up and existing_lower is not None and tok == "*")
    ]
    for item in (*tokens, *additions):
        if (key := item.casefold()) not in seen:
            seen.add(key)
            merged.append(item)
    return ",".join(merged)


class _SetupCancelled(BaseException):
    """Internal signal bridge raised when SIGTERM arrives during setup.py."""


def _pgid_alive(pgid: int) -> bool:
    try:
        os.killpg(pgid, 0)
        return True
    except PermissionError:
        return True
    except OSError:
        return False


def _wait_until(done: Callable[[], bool], timeout: float = 3.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline and not done():
        time.sleep(0.05)


def _ignore_oserror(fn: Callable[[], object]) -> None:
    try:
        fn()
    except OSError:
        pass


def terminate_process_group(proc: subprocess.Popen, pgid: int | None = None) -> None:
    if os.name == "nt":
        if proc.poll() is None:
            taskkill_tree(proc.pid)
            _ignore_oserror(proc.kill)
    else:
        group_id = pgid
        if group_id is None:
            try:
                group_id = os.getpgid(proc.pid)
            except OSError:
                group_id = None
        if group_id is not None:
            def _group_gone() -> bool:
                proc.poll()
                return proc.returncode is not None and not _pgid_alive(group_id)

            for sig in (signal.SIGTERM, signal.SIGKILL):
                if sig == signal.SIGKILL and not (_pgid_alive(group_id) or proc.poll() is None):
                    break
                _ignore_oserror(lambda s=sig: os.killpg(group_id, s))
                _wait_until(_group_gone)
        elif proc.poll() is None:
            _ignore_oserror(proc.terminate)
            _wait_until(lambda: proc.poll() is not None)
            if proc.poll() is None:
                _ignore_oserror(proc.kill)
    try:
        proc.wait(timeout=3.0)
    except subprocess.TimeoutExpired:
        pass


def build_setup_command(
    out: Path, venv_python: Path, data_dir: Path, *,
    system: str, family: str | None, model: str | None, context: int | None,
    backend: str | None, model_source: str | None, gguf_path: Path | None,
) -> list[str]:
    setup_script = resolve_polystrata_setup_script(out) or (out / "setup.py")
    cmd = [
        str(venv_python), "-u", str(setup_script), "--yes", "--no-start", "--data-dir", str(data_dir),
    ]
    for flag, val in (("--family", family), ("--model", model), ("--source", model_source)):
        if val:
            cmd.extend([flag, val])
    if context is not None:
        cmd.extend(["--context", str(context)])
    if backend in ("cuda", "hip") and system != "Darwin":
        cmd.extend(["--backend", backend])
    if gguf_path is not None:
        if system == "Darwin":
            cmd.extend(["--gguf-dir", str(gguf_path if gguf_path.is_dir() else gguf_path.parent), "--no-download-models"])
        else:
            cmd.extend(["--custom-gguf", str(gguf_path)])
    return cmd


def _prepare_setup_env(
    root: Path, *, model_source: str | None, proxy_origin: str | None
) -> dict[str, str]:
    config_dir = root / CONFIG_DIR_NAME
    if os.path.lexists(config_dir) and (linked(config_dir) or not config_dir.is_dir()):
        raise PreparationError("output_exists")
    config_dir.mkdir(parents=True, exist_ok=True)
    env = {
        **os.environ, "PYTHONUNBUFFERED": "1", "PYTHONUTF8": "1",
        "APPDATA" if os.name == "nt" else "XDG_CONFIG_HOME": str(config_dir),
    }
    if model_source:
        env["STRATA_SOURCE"] = model_source
    if proxy_origin:
        env.update(proxy_env_dict(proxy_origin))
        if (model_source or "").strip().lower() == "modelscope":
            env["NO_PROXY"] = env["no_proxy"] = _merge_no_proxy(
                env.get("NO_PROXY"), env.get("no_proxy"), _MODELSCOPE_NO_PROXY_HOSTS
            )
    return env


def _extract_human_error(cleaned: str) -> str | None:
    stripped = cleaned.strip()
    return (stripped[3:].strip() or None) if stripped.startswith("[X]") else None


@contextmanager
def _sigterm_cancel_guard():
    install = hasattr(signal, "SIGTERM") and threading.current_thread() is threading.main_thread()
    previous = None
    if install:
        def _handle(_signum, _frame):
            raise _SetupCancelled

        previous = signal.signal(signal.SIGTERM, _handle)
    try:
        yield
    finally:
        if install and previous is not None:
            signal.signal(signal.SIGTERM, previous)


def _setup_err(reason: str, stage: str, detail_reason: str, *, log_path: Path | None = None, code: int = 2, **extra) -> PreparationError:
    details: dict[str, object] = {**failure_details(stage, detail_reason), **extra}
    if log_path is not None:
        details["log_path"] = str(log_path)
    return PreparationError(reason, code=code, details=details)


def _split_buffer(buf: str) -> tuple[list[str], str]:
    lines: list[str] = []
    while True:
        idx_n, idx_r = buf.find("\n"), buf.find("\r")
        if idx_n == -1 and idx_r == -1:
            return lines, buf
        cut = idx_n if idx_r == -1 else idx_r if idx_n == -1 else min(idx_n, idx_r)
        lines.append(buf[:cut])
        buf = buf[cut + 1 :]


class _SetupKwargs(TypedDict):
    system: str
    family: str | None
    model: str | None
    context: int | None
    backend: str | None
    model_source: str | None
    gguf_path: Path | None
    proxy_origin: str | None
    timeout_seconds: float
    emitter: ProgressEmitter


@dataclass(frozen=True)
class _SetupRequest:
    root: Path
    venv_python: Path
    data_dir: Path
    log_path: Path
    mode: Literal["text", "jsonl"]
    system: str
    family: str | None
    model: str | None
    context: int | None
    backend: str | None
    model_source: str | None
    gguf_path: Path | None
    proxy_origin: str | None
    timeout_seconds: float
    emitter: ProgressEmitter


@dataclass
class _SetupState:
    mode: Literal["text", "jsonl"]
    emitter: ProgressEmitter
    stage: str
    step: int | None
    last_error: str | None = None
    last_error_meta: JSONRecord | None = None
    human_error: str | None = None
    last_stderr: str | None = None
    reported_run_config: str | None = None


@dataclass
class _LogWriter:
    log_file: IO[str]
    log_bytes: int = 0
    truncated: bool = False

    def write(self, text: str) -> str:
        cleaned = sanitize_log_line(text)
        if not cleaned:
            return ""
        size = len(cleaned.encode("utf-8")) + 1
        if self.log_bytes + size + _TRUNCATED_NOTICE_BYTES <= _MAX_LOG_BYTES:
            self.log_file.write(cleaned + "\n")
            self.log_file.flush()
            self.log_bytes += size
        elif not self.truncated:
            self.log_file.write(_TRUNCATED_NOTICE)
            self.log_file.flush()
            self.log_bytes += _TRUNCATED_NOTICE_BYTES
            self.truncated = True
        return cleaned


def _spawn_setup_process(
    cmd: list[str], root: Path, env: dict[str, str], mode: Literal["text", "jsonl"]
) -> subprocess.Popen[bytes]:
    stderr = subprocess.PIPE if mode == "jsonl" else subprocess.STDOUT
    if sys.platform == "win32":
        return subprocess.Popen(
            cmd, cwd=str(root), env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
            stderr=stderr, bufsize=0, creationflags=subprocess.CREATE_NEW_PROCESS_GROUP,
        )
    return subprocess.Popen(
        cmd, cwd=str(root), env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
        stderr=stderr, bufsize=0, start_new_session=True,
    )


def _start_stream_pumps(
    proc: subprocess.Popen[bytes], mode: Literal["text", "jsonl"]
) -> tuple[list[tuple[str, int]], queue.Queue[tuple[str, bytes | None]], list[threading.Thread]]:
    assert proc.stdout is not None
    stream_fds = [("out", proc.stdout.fileno())]
    if mode == "jsonl":
        assert proc.stderr is not None
        stream_fds.append(("err", proc.stderr.fileno()))
    events: queue.Queue[tuple[str, bytes | None]] = queue.Queue()

    def _pump(stream_name: str, fd: int) -> None:
        try:
            while data := os.read(fd, 4096):
                events.put((stream_name, data))
        except OSError:
            pass
        finally:
            events.put((stream_name, None))

    threads = [threading.Thread(target=_pump, args=item, daemon=True) for item in stream_fds]
    for thread in threads:
        thread.start()
    return stream_fds, events, threads


def _handle_setup_line(state: _SetupState, writer: _LogWriter, stream_name: str, raw_line: str) -> None:
    if state.mode == "text":
        state.stage, state.step = parse_setup_line(writer.write(raw_line), state.stage, state.step, state.emitter)
        return
    if stream_name != "out":
        if cleaned := writer.write(raw_line):
            if err_line := _extract_human_error(cleaned):
                state.human_error = err_line
            else:
                state.last_stderr = cleaned
        return
    parsed = parse_setup_jsonl_line(raw_line, state.stage, state.step, state.emitter, step_total=3)
    state.stage, state.step = parsed.stage, parsed.step
    if parsed.run_config:
        state.reported_run_config = parsed.run_config
    if parsed.error_detail:
        state.last_error = sanitize_log_line(parsed.error_detail)
        state.last_error_meta = parsed.error_meta
        writer.write(f"[error] {state.last_error}")
    elif not parsed.matched:
        cleaned = writer.write(raw_line)
        if err_line := _extract_human_error(cleaned):
            state.human_error = err_line
        state.stage, state.step = parse_setup_line(cleaned, state.stage, state.step, state.emitter)


def _flush_stream_chunk(
    decoder: codecs.IncrementalDecoder, buffers: dict[str, str], stream_name: str,
    chunk: bytes | None, state: _SetupState, writer: _LogWriter,
) -> None:
    text = decoder.decode(b"" if chunk is None else chunk, final=chunk is None)
    if text:
        lines, buffers[stream_name] = _split_buffer(buffers[stream_name] + text)
        for line in lines:
            _handle_setup_line(state, writer, stream_name, line)
    if chunk is None and buffers[stream_name]:
        _handle_setup_line(state, writer, stream_name, buffers[stream_name])
        buffers[stream_name] = ""


def _drain_setup_streams(
    proc: subprocess.Popen[bytes], pgid: int | None, req: _SetupRequest, state: _SetupState
) -> None:
    stream_fds, events, threads = _start_stream_pumps(proc, req.mode)
    decoders = {name: codecs.getincrementaldecoder("utf-8")("replace") for name, _ in stream_fds}
    buffers = {name: "" for name, _ in stream_fds}
    open_streams = len(stream_fds)
    deadline = time.monotonic() + float(req.timeout_seconds)
    with req.log_path.open("w", encoding="utf-8", errors="replace", newline="\n") as log_file:
        writer = _LogWriter(log_file)
        while open_streams > 0:
            if time.monotonic() > deadline:
                terminate_process_group(proc, pgid)
                raise _setup_err("polystrata_setup_timeout", state.stage, "timeout", log_path=req.log_path)
            try:
                stream_name, chunk = events.get(timeout=0.2)
            except queue.Empty:
                continue
            if chunk is None:
                open_streams -= 1
            _flush_stream_chunk(decoders[stream_name], buffers, stream_name, chunk, state, writer)
    for thread in threads:
        thread.join(timeout=2.0)


def _raise_setup_failure(rc: int, req: _SetupRequest, state: _SetupState) -> None:
    extra: JSONRecord = {"exit_code": rc}
    if req.mode == "jsonl":
        if detail_msg := (state.last_error or state.human_error or state.last_stderr):
            extra["detail"] = detail_msg[:300]
        if state.last_error_meta:
            extra.update(
                {k: sanitize_log_line(v) if isinstance(v, str) else v for k, v in state.last_error_meta.items()}
            )
    raise _setup_err("polystrata_setup_failed", state.stage, "polystrata_setup_failed", log_path=req.log_path, **extra)


def _prepare_setup_launch(req: _SetupRequest) -> tuple[list[str], dict[str, str], _SetupState]:
    cmd = build_setup_command(
        req.root, req.venv_python, req.data_dir, system=req.system, family=req.family, model=req.model,
        context=req.context, backend=req.backend, model_source=req.model_source, gguf_path=req.gguf_path,
    )
    if req.mode == "jsonl" and req.system != "Darwin":
        cmd.extend(["--output", "jsonl"])
    env = _prepare_setup_env(req.root, model_source=req.model_source, proxy_origin=req.proxy_origin)
    if os.path.lexists(req.log_path) and (linked(req.log_path) or req.log_path.is_dir()):
        raise PreparationError("output_exists")
    is_jsonl = req.mode == "jsonl"
    state = _SetupState(
        mode=req.mode, emitter=req.emitter,
        stage="downloading_model" if is_jsonl else "setup_engine",
        step=2 if is_jsonl else 3,
    )
    req.emitter.update(
        state.stage, 0, None, step=state.step, step_total=3 if is_jsonl else 4, force=True,
        detail=f"acquiring PolyStrata model {req.family}/{req.model}" if is_jsonl else "running PolyStrata setup.py",
    )
    return cmd, env, state


def _cleanup_setup_process(proc: subprocess.Popen[bytes] | None, pgid: int | None) -> None:
    if proc is None:
        return
    if proc.poll() is None or (pgid is not None and _pgid_alive(pgid)):
        terminate_process_group(proc, pgid)
    for pipe in (proc.stdout, proc.stderr):
        if pipe is not None:
            _ignore_oserror(pipe.close)


def _wait_setup_process(proc: subprocess.Popen[bytes], pgid: int | None, req: _SetupRequest, state: _SetupState) -> int:
    try:
        return proc.wait(timeout=5.0)
    except subprocess.TimeoutExpired:
        terminate_process_group(proc, pgid)
        raise _setup_err("polystrata_setup_timeout", state.stage, "timeout", log_path=req.log_path) from None


def _run_setup(req: _SetupRequest) -> str | None:
    cmd, env, state = _prepare_setup_launch(req)
    proc: subprocess.Popen[bytes] | None = None
    pgid: int | None = None
    with _sigterm_cancel_guard():
        try:
            try:
                proc = _spawn_setup_process(cmd, req.root, env, req.mode)
            except OSError as exc:
                raise _setup_err("polystrata_setup_failed", state.stage, classify_os_error(exc)) from None
            pgid = proc.pid if os.name != "nt" else None
            _drain_setup_streams(proc, pgid, req, state)
            rc = _wait_setup_process(proc, pgid, req, state)
        except (KeyboardInterrupt, _SetupCancelled):
            if proc is not None:
                terminate_process_group(proc, pgid)
            raise _setup_err("polystrata_setup_cancelled", state.stage, "cancelled", log_path=req.log_path, code=130) from None
        finally:
            _cleanup_setup_process(proc, pgid)
    if rc != 0:
        _raise_setup_failure(rc, req, state)
    return state.reported_run_config


def run_setup_process(out: Path, venv_python: Path, data_dir: Path, **kw: Unpack[_SetupKwargs]) -> Path:
    log_path = out / SETUP_LOG_NAME
    _run_setup(_SetupRequest(root=out, venv_python=venv_python, data_dir=data_dir, log_path=log_path, mode="text", **kw))
    return log_path


def run_jsonl_setup(
    inst_root: Path, venv_py: Path, data_path: Path, log_path: Path, **kw: Unpack[_SetupKwargs]
) -> str | None:
    """Execute PolyStrata setup.py (JSONL on Linux/Windows, human on macOS) and return run_config."""
    return _run_setup(_SetupRequest(root=inst_root, venv_python=venv_py, data_dir=data_path, log_path=log_path, mode="jsonl", **kw))
