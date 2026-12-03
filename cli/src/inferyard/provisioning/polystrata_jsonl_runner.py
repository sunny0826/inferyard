"""Process-group runner for PolyStrata `setup.py --output jsonl` (stdout JSONL + stderr logs)."""

from __future__ import annotations

import codecs
import os
from pathlib import Path
import queue
import signal
import subprocess
import threading
import time

from inferyard.provisioning.acquire_errors import classify_os_error, failure_details
from inferyard.provisioning.http_client import validate_proxy_origin
from inferyard.provisioning.polystrata_archive import CONFIG_DIR_NAME
from inferyard.provisioning.polystrata_preflight import sanitize_log_line
from inferyard.provisioning.polystrata_progress import parse_setup_jsonl_line, parse_setup_line
from inferyard.provisioning.polystrata_runner import (
    _MAX_LOG_BYTES,
    _MODELSCOPE_NO_PROXY_HOSTS,
    _SetupCancelled,
    _merge_no_proxy,
    _pgid_alive,
    build_setup_command,
    terminate_process_group,
)
from inferyard.provisioning.preparation_io import PreparationError, linked
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = ["run_jsonl_setup"]

_TRUNCATED_NOTICE = "[log truncated at 16 MiB]\n"
_TRUNCATED_NOTICE_BYTES = len(_TRUNCATED_NOTICE.encode("utf-8"))


def _extract_human_error(cleaned: str) -> str | None:
    stripped = cleaned.strip()
    if stripped.startswith("[X]"):
        body = stripped[3:].strip()
        return body or None
    return None


def run_jsonl_setup(
    inst_root: Path,
    venv_py: Path,
    data_path: Path,
    log_path: Path,
    *,
    system: str,
    family: str,
    model: str,
    context: int | None,
    backend: str | None,
    model_source: str | None,
    gguf_path: Path | None,
    proxy_origin: str | None,
    timeout_seconds: float,
    emitter: ProgressEmitter,
) -> str | None:
    """Execute PolyStrata setup.py (JSONL on Linux/Windows, human on macOS) and return run_config."""
    cmd = build_setup_command(
        inst_root,
        venv_py,
        data_path,
        system=system,
        family=family,
        model=model,
        context=context,
        backend=backend,
        model_source=model_source,
        gguf_path=gguf_path,
    )
    if system != "Darwin":
        cmd.extend(["--output", "jsonl"])

    config_dir = inst_root / CONFIG_DIR_NAME
    if os.path.lexists(config_dir) and (linked(config_dir) or not config_dir.is_dir()):
        raise PreparationError("output_exists")
    config_dir.mkdir(parents=True, exist_ok=True)

    env = dict(os.environ)
    env["PYTHONUNBUFFERED"] = "1"
    env["PYTHONUTF8"] = "1"
    if os.name == "nt":
        env["APPDATA"] = str(config_dir)
    else:
        env["XDG_CONFIG_HOME"] = str(config_dir)
    if model_source:
        env["STRATA_SOURCE"] = model_source
    if proxy_origin:
        validated = validate_proxy_origin(proxy_origin)
        assert validated is not None
        for key in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
            env[key] = validated
        if (model_source or "").strip().lower() == "modelscope":
            merged = _merge_no_proxy(
                env.get("NO_PROXY"), env.get("no_proxy"), _MODELSCOPE_NO_PROXY_HOSTS
            )
            env["NO_PROXY"] = merged
            env["no_proxy"] = merged

    if os.path.lexists(log_path) and (linked(log_path) or log_path.is_dir()):
        raise PreparationError("output_exists")

    emitter.update(
        "downloading_model",
        0,
        None,
        step=2,
        step_total=3,
        detail=f"acquiring PolyStrata model {family}/{model}",
        force=True,
    )

    popen_kwargs: dict[str, object] = {
        "cwd": str(inst_root),
        "env": env,
        "stdin": subprocess.DEVNULL,
        "stdout": subprocess.PIPE,
        "stderr": subprocess.PIPE,
        "bufsize": 0,
    }
    if os.name == "nt":
        popen_kwargs["creationflags"] = subprocess.CREATE_NEW_PROCESS_GROUP
    else:
        popen_kwargs["start_new_session"] = True

    install_sigterm = (
        hasattr(signal, "SIGTERM") and threading.current_thread() is threading.main_thread()
    )
    previous_sigterm = None
    if install_sigterm:

        def _handle_sigterm(_signum, _frame):
            raise _SetupCancelled

        previous_sigterm = signal.signal(signal.SIGTERM, _handle_sigterm)

    proc: subprocess.Popen | None = None
    pgid: int | None = None
    current_stage = "downloading_model"
    current_step: int | None = 2
    last_error: str | None = None
    last_error_meta: dict[str, object] | None = None
    human_error: str | None = None
    last_stderr: str | None = None
    reported_run_config: str | None = None
    log_bytes = 0
    truncated = False

    try:
        try:
            proc = subprocess.Popen(cmd, **popen_kwargs)
        except OSError as exc:
            raise PreparationError(
                "polystrata_setup_failed",
                code=2,
                details=failure_details(current_stage, classify_os_error(exc)),
            ) from None
        if os.name != "nt":
            pgid = proc.pid
        assert proc.stdout is not None and proc.stderr is not None
        events: queue.Queue[tuple[str, bytes | None]] = queue.Queue()

        def _pump(stream_name: str, fd: int) -> None:
            try:
                while True:
                    chunk = os.read(fd, 4096)
                    if not chunk:
                        break
                    events.put((stream_name, chunk))
            except OSError:
                pass
            finally:
                events.put((stream_name, None))

        t_out = threading.Thread(target=_pump, args=("out", proc.stdout.fileno()), daemon=True)
        t_err = threading.Thread(target=_pump, args=("err", proc.stderr.fileno()), daemon=True)
        t_out.start()
        t_err.start()

        decoders = {
            "out": codecs.getincrementaldecoder("utf-8")("replace"),
            "err": codecs.getincrementaldecoder("utf-8")("replace"),
        }
        buffers = {"out": "", "err": ""}
        open_streams = 2
        deadline = time.monotonic() + float(timeout_seconds)

        with log_path.open("w", encoding="utf-8", errors="replace", newline="\n") as log_file:

            def _write_log(text: str) -> None:
                nonlocal log_bytes, truncated
                cleaned = sanitize_log_line(text)
                if not cleaned:
                    return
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

            def _handle_line(stream_name: str, raw_line: str) -> None:
                nonlocal current_stage, current_step, last_error, last_error_meta
                nonlocal human_error, last_stderr, reported_run_config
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
                        cleaned = sanitize_log_line(raw_line)
                        _write_log(cleaned)
                        if err_line := _extract_human_error(cleaned):
                            human_error = err_line
                        current_stage, current_step = parse_setup_line(
                            cleaned, current_stage, current_step, emitter
                        )
                else:
                    cleaned = sanitize_log_line(raw_line)
                    _write_log(cleaned)
                    if cleaned:
                        if err_line := _extract_human_error(cleaned):
                            human_error = err_line
                        else:
                            last_stderr = cleaned

            while open_streams > 0:
                if time.monotonic() > deadline:
                    terminate_process_group(proc, pgid)
                    raise PreparationError(
                        "polystrata_setup_timeout",
                        code=2,
                        details={
                            **failure_details(current_stage, "timeout"),
                            "log_path": str(log_path),
                        },
                    )
                try:
                    stream_name, chunk = events.get(timeout=0.2)
                except queue.Empty:
                    continue
                if chunk is None:
                    open_streams -= 1
                    text = decoders[stream_name].decode(b"", final=True)
                else:
                    text = decoders[stream_name].decode(chunk, final=False)
                if text:
                    buffers[stream_name] += text
                    while True:
                        buf = buffers[stream_name]
                        idx_n, idx_r = buf.find("\n"), buf.find("\r")
                        if idx_n == -1 and idx_r == -1:
                            break
                        cut = (
                            idx_n
                            if idx_r == -1
                            else idx_r
                            if idx_n == -1
                            else min(idx_n, idx_r)
                        )
                        line = buf[:cut]
                        buffers[stream_name] = buf[cut + 1 :]
                        _handle_line(stream_name, line)
                if chunk is None and buffers[stream_name]:
                    _handle_line(stream_name, buffers[stream_name])
                    buffers[stream_name] = ""

        t_out.join(timeout=2.0)
        t_err.join(timeout=2.0)
        rc = proc.wait(timeout=5.0)
    except (KeyboardInterrupt, _SetupCancelled):
        if proc is not None:
            terminate_process_group(proc, pgid)
        raise PreparationError(
            "polystrata_setup_cancelled",
            code=130,
            details={**failure_details(current_stage, "cancelled"), "log_path": str(log_path)},
        ) from None
    finally:
        if proc is not None and (proc.poll() is None or (pgid is not None and _pgid_alive(pgid))):
            terminate_process_group(proc, pgid)
        if install_sigterm and previous_sigterm is not None:
            signal.signal(signal.SIGTERM, previous_sigterm)
        for pipe in (proc.stdout, proc.stderr) if proc is not None else ():
            if pipe is not None:
                try:
                    pipe.close()
                except OSError:
                    pass

    if rc != 0:
        details: dict[str, object] = {
            **failure_details(current_stage, "polystrata_setup_failed"),
            "exit_code": rc,
            "log_path": str(log_path),
        }
        detail_msg = last_error or human_error or last_stderr
        if detail_msg:
            details["detail"] = detail_msg[:300]
        if last_error_meta:
            for k, v in last_error_meta.items():
                details[k] = sanitize_log_line(v) if isinstance(v, str) else v
        raise PreparationError("polystrata_setup_failed", code=2, details=details)
    return reported_run_config
