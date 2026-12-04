"""Persistent pre-warmed CLI worker supporting Gate 0 --stdio and local --daemon-sock."""

from __future__ import annotations

import _thread
import io
import json
import os
import queue
import signal
import socket
import stat
import sys
import threading
import time
import uuid
from collections.abc import Callable
from pathlib import Path


def _warmup_runtime() -> None:
    """Eagerly load heavy runtime modules, compiled schemas, and static OS hardware caches."""
    import asyncio  # noqa: F401
    import httpcore  # noqa: F401
    import httpx  # noqa: F401
    import psutil  # noqa: F401

    from inferyard.adapters.local_engines import LocalEngineAdapter  # noqa: F401
    from inferyard.adapters.prism import PrismAdapter  # noqa: F401
    from inferyard.analysis import ledger, run_projection, scoring  # noqa: F401
    from inferyard.bundles.registry import catalog  # noqa: F401
    from inferyard.config import (  # noqa: F401
        community_candidates,
        context_speed_plan,
        loader,
        planning,
        service_binding,
    )
    from inferyard.config.local_engines import binding, candidate  # noqa: F401
    from inferyard.contracts.validation import _compiled_nodes
    from inferyard.platforms.local_engines import service as local_service  # noqa: F401
    from inferyard.provenance import tool_source_hash
    from inferyard.reporting import studio_report  # noqa: F401
    from inferyard.runtime import batch_runner, history_read, runner, trial_runner  # noqa: F401

    _compiled_nodes()
    tool_source_hash()
    try:
        catalog()
    except Exception:
        pass
    if sys.platform == "darwin":
        try:
            from inferyard.platforms.device_macos import apple_gpu_snapshot
            from inferyard.platforms.engine_fit_macos_listener import warm_listener_scan
            from inferyard.platforms.power_macos import refresh_native
            from inferyard.platforms.sensors_macos import warm_sensors

            apple_gpu_snapshot(unified_memory=True)
            warm_sensors()
            refresh_native()
            warm_listener_scan()
        except Exception:
            pass


def _sync_environ(target: dict[str, str]) -> None:
    current = os.environ
    for key in [k for k in current if k not in target]:
        del current[key]
    for key, val in target.items():
        if current.get(key) != val:
            current[key] = val


class _LiveStderrWriter(io.TextIOBase):
    """Captures full stderr text while immediately emitting complete lines as live frames."""

    def __init__(self, emit_line: Callable[[str], None]) -> None:
        self._emit_line = emit_line
        self._full: list[str] = []
        self._pending = ""

    def writable(self) -> bool:
        return True

    def write(self, text: str) -> int:
        if not text:
            return 0
        self._full.append(text)
        self._pending += text
        while "\n" in self._pending:
            line, self._pending = self._pending.split("\n", 1)
            self._emit_line(line.removesuffix("\r"))
        return len(text)

    def flush_trailing(self) -> None:
        if self._pending:
            line, self._pending = self._pending, ""
            self._emit_line(line.removesuffix("\r"))

    def getvalue(self) -> str:
        return "".join(self._full)


class _CancelTracker:
    def __init__(self) -> None:
        self.lock = threading.Lock()
        self.active_id: object = None
        self.cancelled_ids: set[object] = set()

    def request_cancel(self, req_id: object) -> None:
        with self.lock:
            if self.active_id is not None and req_id == self.active_id:
                self.cancelled_ids.add(req_id)
                _thread.interrupt_main()
            elif req_id is not None:
                self.cancelled_ids.add(req_id)

    def begin(self, req_id: object) -> bool:
        with self.lock:
            if req_id in self.cancelled_ids:
                self.cancelled_ids.discard(req_id)
                return False
            self.active_id = req_id
            return True

    def end(self, req_id: object) -> bool:
        with self.lock:
            was_cancelled = req_id in self.cancelled_ids
            self.cancelled_ids.discard(req_id)
            if self.active_id == req_id:
                self.active_id = None
            return was_cancelled


def _execute_one_request(
    req: dict,
    write_frame: Callable[[dict], None],
    tracker: _CancelTracker,
    real_stdout,
    real_stderr,
) -> None:
    from inferyard.cli import _inprocess_main
    from inferyard.runtime.live_events import live_event_sink

    req_id = req.get("id")
    raw_argv = req.get("argv")
    argv = [str(item) for item in raw_argv] if isinstance(raw_argv, list) else []
    req_cwd = req.get("cwd")
    req_env = req.get("env")
    stream_events = bool(req.get("stream_events", False))

    stdout_buf = io.StringIO()
    stderr_writer = _LiveStderrWriter(
        lambda line: write_frame({"id": req_id, "type": "stderr", "line": line})
    )
    event_cb = (
        (lambda ev: write_frame({"id": req_id, "type": "event", "event": ev}))
        if stream_events
        else None
    )

    saved_env = dict(os.environ)
    saved_cwd = os.getcwd()
    exit_code = 0

    try:
        if not tracker.begin(req_id):
            stderr_writer.write("cancelled\n")
            exit_code = 130
        else:
            if isinstance(req_env, dict):
                _sync_environ({str(k): str(v) for k, v in req_env.items()})
            if isinstance(req_cwd, str) and req_cwd:
                os.chdir(req_cwd)
            sys.stdout = stdout_buf
            sys.stderr = stderr_writer
            from contextlib import nullcontext

            busy_ctx = nullcontext()
            if sys.platform == "darwin":
                from inferyard.platforms.sensors_macos import foreground_busy

                busy_ctx = foreground_busy()
            with busy_ctx, live_event_sink(event_cb, worker_mode=True):
                try:
                    exit_code = _inprocess_main(argv)
                except SystemExit as exc:
                    if exc.code is None:
                        exit_code = 0
                    elif isinstance(exc.code, int):
                        exit_code = exc.code
                    else:
                        stderr_writer.write(f"{exc.code}\n")
                        exit_code = 2
                except KeyboardInterrupt:
                    if "cancelled" not in stderr_writer.getvalue():
                        stderr_writer.write("cancelled\n")
                    exit_code = 130
    except KeyboardInterrupt:
        exit_code = 130
    except OSError as exc:
        stderr_writer.write(f"local input/output error; check file accessibility ({exc})\n")
        exit_code = 4
    finally:
        was_cancelled = tracker.end(req_id)
        try:
            sys.stdout = real_stdout
            sys.stderr = real_stderr
            _sync_environ(saved_env)
            os.chdir(saved_cwd)
        except KeyboardInterrupt:
            exit_code = 130
            sys.stdout = real_stdout
            sys.stderr = real_stderr
            _sync_environ(saved_env)
            try:
                os.chdir(saved_cwd)
            except OSError:
                pass
        except OSError:
            pass
        if was_cancelled and exit_code == 0:
            exit_code = 130

    try:
        stderr_writer.flush_trailing()
        write_frame(
            {
                "id": req_id,
                "type": "done",
                "exit_code": int(exit_code),
                "stdout": stdout_buf.getvalue(),
                "stderr": stderr_writer.getvalue(),
            }
        )
    except KeyboardInterrupt:
        write_frame(
            {
                "id": req_id,
                "type": "done",
                "exit_code": 130,
                "stdout": stdout_buf.getvalue(),
                "stderr": stderr_writer.getvalue(),
            }
        )
    if sys.platform == "darwin":
        from inferyard.platforms.sensors_macos import notify_idle_after_request

        notify_idle_after_request()


def _serve_stdio() -> int:
    signal.signal(signal.SIGINT, signal.default_int_handler)
    real_stdin = sys.stdin
    real_stdout = sys.stdout
    real_stderr = sys.stderr
    write_lock = threading.Lock()
    tracker = _CancelTracker()
    exec_queue: queue.Queue[dict | None] = queue.Queue()

    def write_frame(frame: dict) -> None:
        line = json.dumps(frame, ensure_ascii=False, allow_nan=False, separators=(",", ":")) + "\n"
        with write_lock:
            real_stdout.write(line)
            real_stdout.flush()

    _warmup_runtime()
    write_frame({"inferyard_worker": 1, "pid": os.getpid()})

    def _reader() -> None:
        try:
            while True:
                raw = real_stdin.readline()
                if not raw:
                    break
                text = raw.strip()
                if not text:
                    continue
                try:
                    msg = json.loads(text)
                except ValueError:
                    continue
                if not isinstance(msg, dict):
                    continue
                op = msg.get("op")
                if op == "exec":
                    exec_queue.put(msg)
                elif op == "cancel":
                    tracker.request_cancel(msg.get("id"))
        except OSError:
            pass
        finally:
            exec_queue.put(None)

    threading.Thread(target=_reader, name="inferyard-worker-stdin", daemon=True).start()

    while True:
        try:
            item = exec_queue.get()
        except KeyboardInterrupt:
            continue
        if item is None:
            return 0
        _execute_one_request(item, write_frame, tracker, real_stdout, real_stderr)


def _serve_daemon_socket(sock_path: Path, idle_timeout: float) -> int:
    if not hasattr(socket, "AF_UNIX"):
        return 2
    signal.signal(signal.SIGINT, signal.default_int_handler)
    sock_dir = sock_path.parent
    sock_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
    st = sock_dir.lstat()
    if not stat.S_ISDIR(st.st_mode) or (hasattr(os, "getuid") and st.st_uid != os.getuid()):
        return 2
    os.chmod(sock_dir, 0o700)

    _warmup_runtime()

    tmp_sock = sock_dir / f".bind-{os.getpid()}-{uuid.uuid4().hex[:8]}.sock"
    server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    bound_ino: int | None = None
    try:
        old_umask = os.umask(0o177)
        try:
            server.bind(str(tmp_sock))
        finally:
            os.umask(old_umask)
        os.chmod(tmp_sock, 0o600)
        server.listen(2)
        os.replace(tmp_sock, sock_path)
        bound_ino = sock_path.lstat().st_ino
        server.settimeout(1.0)

        real_stdout = sys.stdout
        real_stderr = sys.stderr
        last_active = time.monotonic()

        while True:
            if time.monotonic() - last_active >= idle_timeout:
                return 0
            try:
                cur_st = sock_path.lstat()
                if cur_st.st_ino != bound_ino:
                    return 0
            except OSError:
                return 0
            try:
                conn, _ = server.accept()
            except TimeoutError:
                continue
            except KeyboardInterrupt:
                continue
            except OSError:
                return 0

            with conn:
                conn.settimeout(5.0)
                write_lock = threading.Lock()
                tracker = _CancelTracker()
                exec_box: queue.Queue[dict | None] = queue.Queue()

                def send_conn_frame(
                    frame: dict, _conn: socket.socket = conn, _lk: threading.Lock = write_lock
                ) -> None:
                    raw = (
                        json.dumps(frame, ensure_ascii=False, allow_nan=False, separators=(",", ":"))
                        + "\n"
                    ).encode("utf-8")
                    with _lk:
                        try:
                            _conn.sendall(raw)
                        except OSError:
                            pass

                send_conn_frame({"inferyard_worker": 1, "pid": os.getpid()})

                buf = b""
                req: dict | None = None
                try:
                    while req is None:
                        chunk = conn.recv(65536)
                        if not chunk:
                            break
                        buf += chunk
                        while b"\n" in buf:
                            line, buf = buf.split(b"\n", 1)
                            text = line.strip().decode("utf-8", errors="replace")
                            if not text:
                                continue
                            msg = json.loads(text)
                            if isinstance(msg, dict):
                                if msg.get("op") == "exec" and req is None:
                                    req = msg
                                elif msg.get("op") == "cancel":
                                    tracker.request_cancel(msg.get("id"))
                except (OSError, ValueError):
                    req = None

                if req is not None:
                    def _cancel_reader(
                        _conn: socket.socket = conn,
                        _init_buf: bytes = buf,
                        _tracker: _CancelTracker = tracker,
                    ) -> None:
                        rbuf = _init_buf
                        try:
                            _conn.settimeout(None)
                            while True:
                                while b"\n" in rbuf:
                                    ln, rbuf = rbuf.split(b"\n", 1)
                                    txt = ln.strip().decode("utf-8", errors="replace")
                                    if not txt:
                                        continue
                                    m = json.loads(txt)
                                    if isinstance(m, dict) and m.get("op") == "cancel":
                                        _tracker.request_cancel(m.get("id"))
                                chk = _conn.recv(4096)
                                if not chk:
                                    break
                                rbuf += chk
                        except (OSError, ValueError):
                            pass

                    threading.Thread(
                        target=_cancel_reader, name="inferyard-daemon-cancel", daemon=True
                    ).start()
                    _execute_one_request(req, send_conn_frame, tracker, real_stdout, real_stderr)
                last_active = time.monotonic()
    finally:
        server.close()
        try:
            tmp_sock.unlink(missing_ok=True)
        except OSError:
            pass
        if bound_ino is not None:
            try:
                if sock_path.lstat().st_ino == bound_ino:
                    sock_path.unlink(missing_ok=True)
            except OSError:
                pass


def serve_worker(
    *, stdio: bool = False, daemon_sock: Path | None = None, idle_timeout: float = 180.0
) -> int:
    if stdio:
        return _serve_stdio()
    if daemon_sock is not None:
        return _serve_daemon_socket(Path(daemon_sock), idle_timeout=max(1.0, float(idle_timeout)))
    return 2


def serve_daemon_main() -> int:
    if len(sys.argv) < 2:
        return 2
    idle = float(sys.argv[2]) if len(sys.argv) >= 3 else 180.0
    return _serve_daemon_socket(Path(sys.argv[1]), idle_timeout=max(1.0, idle))
