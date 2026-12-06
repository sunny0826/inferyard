"""Isolated process-group runner for PolyStrata setup.py (text and JSONL modes)."""

from __future__ import annotations

import codecs
from collections.abc import Callable
from contextlib import contextmanager
import os
from pathlib import Path
import queue
import signal
import subprocess
import threading
import time
from typing import Literal

from inferyard.platforms.local_engines.detect_polystrata import resolve_polystrata_setup_script
from inferyard.provisioning.acquire_errors import classify_os_error, failure_details
from inferyard.provisioning.http_client import proxy_env_dict
from inferyard.provisioning.polystrata_archive import CONFIG_DIR_NAME, SETUP_LOG_NAME
from inferyard.provisioning.polystrata_preflight import sanitize_log_line
from inferyard.provisioning.polystrata_progress import parse_setup_jsonl_line, parse_setup_line
from inferyard.provisioning.preparation_io import PreparationError, linked
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = [
    "build_setup_command",
    "parse_setup_line",
    "run_jsonl_setup",
    "run_setup_process",
    "terminate_process_group",
]

_MAX_LOG_BYTES = 16 * 1024 * 1024
_TRUNCATED_NOTICE = "[log truncated at 16 MiB]\n"
_TRUNCATED_NOTICE_BYTES = len(_TRUNCATED_NOTICE.encode("utf-8"))
_MODELSCOPE_NO_PROXY_HOSTS = ("modelscope.cn", ".modelscope.cn")


def _merge_no_proxy(
    existing_upper: str | None, existing_lower: str | None, additions: tuple[str, ...]
) -> str:
    active = existing_lower if existing_lower is not None else existing_upper
    if active is not None and active.strip() == "*":
        return "*"
    merged: list[str] = []
    seen: set[str] = set()
    for is_upper, raw in ((True, existing_upper), (False, existing_lower)):
        for part in (raw or "").split(","):
            token = part.strip()
            if token and not (is_upper and existing_lower is not None and token == "*"):
                if (key := token.casefold()) not in seen:
                    seen.add(key)
                    merged.append(token)
    for host in additions:
        if (key := host.casefold()) not in seen:
            seen.add(key)
            merged.append(host)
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
            try:
                subprocess.run(
                    ["taskkill", "/T", "/F", "/PID", str(proc.pid)],
                    stdin=subprocess.DEVNULL, capture_output=True, timeout=5, check=False,
                )
            except (OSError, subprocess.SubprocessError):
                pass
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
        **os.environ,
        "PYTHONUNBUFFERED": "1",
        "PYTHONUTF8": "1",
        ("APPDATA" if os.name == "nt" else "XDG_CONFIG_HOME"): str(config_dir),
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


def _run_setup(
    root: Path, venv_python: Path, data_dir: Path, log_path: Path, *,
    mode: Literal["text", "jsonl"], system: str, family: str | None, model: str | None,
    context: int | None, backend: str | None, model_source: str | None,
    gguf_path: Path | None, proxy_origin: str | None, timeout_seconds: float,
    emitter: ProgressEmitter,
) -> str | None:
    cmd = build_setup_command(
        root, venv_python, data_dir, system=system, family=family, model=model,
        context=context, backend=backend, model_source=model_source, gguf_path=gguf_path,
    )
    if mode == "jsonl" and system != "Darwin":
        cmd.extend(["--output", "jsonl"])
    env = _prepare_setup_env(root, model_source=model_source, proxy_origin=proxy_origin)
    if os.path.lexists(log_path) and (linked(log_path) or log_path.is_dir()):
        raise PreparationError("output_exists")

    current_stage = "downloading_model" if mode == "jsonl" else "setup_engine"
    current_step: int | None = 2 if mode == "jsonl" else 3
    step_total = 3 if mode == "jsonl" else 4
    emitter.update(
        current_stage, 0, None, step=current_step, step_total=step_total, force=True,
        detail=f"acquiring PolyStrata model {family}/{model}" if mode == "jsonl" else "running PolyStrata setup.py",
    )

    popen_kwargs: dict[str, object] = {
        "cwd": str(root), "env": env, "stdin": subprocess.DEVNULL, "stdout": subprocess.PIPE,
        "stderr": subprocess.PIPE if mode == "jsonl" else subprocess.STDOUT, "bufsize": 0,
        **({"creationflags": subprocess.CREATE_NEW_PROCESS_GROUP} if os.name == "nt" else {"start_new_session": True}),
    }

    proc: subprocess.Popen | None = None
    pgid: int | None = None
    last_error = human_error = last_stderr = reported_run_config = None
    last_error_meta: dict[str, object] | None = None
    log_bytes, truncated = 0, False

    with _sigterm_cancel_guard():
        try:
            try:
                proc = subprocess.Popen(cmd, **popen_kwargs)
            except OSError as exc:
                raise _setup_err("polystrata_setup_failed", current_stage, classify_os_error(exc)) from None
            if os.name != "nt":
                pgid = proc.pid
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
            for t in threads:
                t.start()

            decoders = {n: codecs.getincrementaldecoder("utf-8")("replace") for n, _ in stream_fds}
            buffers = {n: "" for n, _ in stream_fds}
            open_streams = len(stream_fds)
            deadline = time.monotonic() + float(timeout_seconds)

            with log_path.open("w", encoding="utf-8", errors="replace", newline="\n") as log_file:
                def _write_log(text: str) -> str:
                    nonlocal log_bytes, truncated
                    cleaned = sanitize_log_line(text)
                    if not cleaned:
                        return ""
                    size = len(cleaned.encode("utf-8")) + 1
                    if log_bytes + size + _TRUNCATED_NOTICE_BYTES <= _MAX_LOG_BYTES:
                        log_file.write(cleaned + "\n")
                        log_file.flush()
                        log_bytes += size
                    elif not truncated:
                        log_file.write(_TRUNCATED_NOTICE)
                        log_file.flush()
                        log_bytes += _TRUNCATED_NOTICE_BYTES
                        truncated = True
                    return cleaned

                def _handle_line(stream_name: str, raw_line: str) -> None:
                    nonlocal current_stage, current_step, last_error, last_error_meta
                    nonlocal human_error, last_stderr, reported_run_config
                    if mode == "text":
                        current_stage, current_step = parse_setup_line(
                            _write_log(raw_line), current_stage, current_step, emitter
                        )
                        return
                    if stream_name == "out":
                        parsed = parse_setup_jsonl_line(
                            raw_line, current_stage, current_step, emitter, step_total=3
                        )
                        current_stage, current_step = parsed.stage, parsed.step
                        if parsed.run_config:
                            reported_run_config = parsed.run_config
                        if parsed.error_detail:
                            last_error = sanitize_log_line(parsed.error_detail)
                            last_error_meta = parsed.error_meta
                            _write_log(f"[error] {last_error}")
                        elif not parsed.matched:
                            cleaned = _write_log(raw_line)
                            if err_line := _extract_human_error(cleaned):
                                human_error = err_line
                            current_stage, current_step = parse_setup_line(
                                cleaned, current_stage, current_step, emitter
                            )
                    elif cleaned := _write_log(raw_line):
                        if err_line := _extract_human_error(cleaned):
                            human_error = err_line
                        else:
                            last_stderr = cleaned

                while open_streams > 0:
                    if time.monotonic() > deadline:
                        terminate_process_group(proc, pgid)
                        raise _setup_err("polystrata_setup_timeout", current_stage, "timeout", log_path=log_path)
                    try:
                        stream_name, chunk = events.get(timeout=0.2)
                    except queue.Empty:
                        continue
                    if chunk is None:
                        open_streams -= 1
                    text = decoders[stream_name].decode(b"" if chunk is None else chunk, final=chunk is None)
                    if text:
                        lines, buffers[stream_name] = _split_buffer(buffers[stream_name] + text)
                        for line in lines:
                            _handle_line(stream_name, line)
                    if chunk is None and buffers[stream_name]:
                        _handle_line(stream_name, buffers[stream_name])
                        buffers[stream_name] = ""

            for t in threads:
                t.join(timeout=2.0)
            rc = proc.wait(timeout=5.0)
        except (KeyboardInterrupt, _SetupCancelled):
            if proc is not None:
                terminate_process_group(proc, pgid)
            raise _setup_err("polystrata_setup_cancelled", current_stage, "cancelled", log_path=log_path, code=130) from None
        finally:
            if proc is not None and (proc.poll() is None or (pgid is not None and _pgid_alive(pgid))):
                terminate_process_group(proc, pgid)
            for pipe in (proc.stdout, proc.stderr) if proc is not None else ():
                if pipe is not None:
                    _ignore_oserror(pipe.close)

    if rc != 0:
        extra: dict[str, object] = {"exit_code": rc}
        if mode == "jsonl":
            if detail_msg := (last_error or human_error or last_stderr):
                extra["detail"] = detail_msg[:300]
            if last_error_meta:
                extra.update({k: sanitize_log_line(v) if isinstance(v, str) else v for k, v in last_error_meta.items()})
        raise _setup_err("polystrata_setup_failed", current_stage, "polystrata_setup_failed", log_path=log_path, **extra)
    return reported_run_config


def run_setup_process(
    out: Path, venv_python: Path, data_dir: Path, *,
    system: str, family: str | None, model: str | None, context: int | None,
    backend: str | None, model_source: str | None, gguf_path: Path | None,
    proxy_origin: str | None, timeout_seconds: float, emitter: ProgressEmitter,
) -> Path:
    log_path = out / SETUP_LOG_NAME
    _run_setup(
        out, venv_python, data_dir, log_path, mode="text", system=system, family=family,
        model=model, context=context, backend=backend, model_source=model_source,
        gguf_path=gguf_path, proxy_origin=proxy_origin, timeout_seconds=timeout_seconds,
        emitter=emitter,
    )
    return log_path


def run_jsonl_setup(
    inst_root: Path, venv_py: Path, data_path: Path, log_path: Path, *,
    system: str, family: str, model: str, context: int | None, backend: str | None,
    model_source: str | None, gguf_path: Path | None, proxy_origin: str | None,
    timeout_seconds: float, emitter: ProgressEmitter,
) -> str | None:
    """Execute PolyStrata setup.py (JSONL on Linux/Windows, human on macOS) and return run_config."""
    return _run_setup(
        inst_root, venv_py, data_path, log_path, mode="jsonl", system=system, family=family,
        model=model, context=context, backend=backend, model_source=model_source,
        gguf_path=gguf_path, proxy_origin=proxy_origin, timeout_seconds=timeout_seconds,
        emitter=emitter,
    )
