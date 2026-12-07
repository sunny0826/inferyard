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
from collections.abc import Callable, Iterator
from contextlib import suppress
from pathlib import Path


def _encode_frame(frame: dict) -> str:
    return json.dumps(frame, ensure_ascii=False, allow_nan=False, separators=(",", ":")) + "\n"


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
    from inferyard.config import community_candidates, context_speed_plan, loader, planning, service_binding  # noqa: F401
    from inferyard.config.local_engines import binding, candidate  # noqa: F401
    from inferyard.contracts.validation import _compiled_nodes
    from inferyard.platforms.local_engines import service as local_service  # noqa: F401
    from inferyard.provenance import tool_source_hash
    from inferyard.reporting import studio_report  # noqa: F401
    from inferyard.runtime import batch_runner, history_read, runner, trial_runner  # noqa: F401

    _compiled_nodes()
    tool_source_hash()
    with suppress(Exception):
        catalog()
    if sys.platform == "darwin":
        with suppress(Exception):
            from inferyard.platforms.device_macos import apple_gpu_snapshot
            from inferyard.platforms.sensors_macos import warm_sensors

            apple_gpu_snapshot(unified_memory=True)
            warm_sensors()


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
            if req_id is None:
                return
            self.cancelled_ids.add(req_id)
            if self.active_id is not None and req_id == self.active_id:
                _thread.interrupt_main()

    def cancel_active(self) -> None:
        with self.lock:
            if self.active_id is not None:
                self.cancelled_ids.add(self.active_id)
                _thread.interrupt_main()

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
    req: dict, write_frame: Callable[[dict], None], tracker: _CancelTracker, real_stdout,
    real_stderr,
) -> None:
    from inferyard.cli import _inprocess_main
    from inferyard.runtime.live_events import live_event_sink

    req_id = req.get("id")
    raw_argv = req.get("argv")
    argv = [str(item) for item in raw_argv] if isinstance(raw_argv, list) else []
    req_cwd, req_env = req.get("cwd"), req.get("env")
    stream_events = bool(req.get("stream_events", False))

    stdout_buf = io.StringIO()
    stderr_writer = _LiveStderrWriter(lambda line: write_frame({"id": req_id, "type": "stderr", "line": line}))
    event_cb = (lambda ev: write_frame({"id": req_id, "type": "event", "event": ev})) if stream_events else None
    saved_env, saved_cwd, exit_code = dict(os.environ), os.getcwd(), 0

    def _restore() -> None:
        sys.stdout, sys.stderr = real_stdout, real_stderr
        _sync_environ(saved_env)
        with suppress(OSError):
            os.chdir(saved_cwd)

    try:
        if not tracker.begin(req_id):
            stderr_writer.write("cancelled\n")
            exit_code = 130
        else:
            if isinstance(req_env, dict):
                _sync_environ({str(k): str(v) for k, v in req_env.items()})
            if isinstance(req_cwd, str) and req_cwd:
                os.chdir(req_cwd)
            sys.stdout, sys.stderr = stdout_buf, stderr_writer
            with live_event_sink(event_cb, worker_mode=True):
                try:
                    exit_code = _inprocess_main(argv)
                except SystemExit as exc:
                    if exc.code is None or isinstance(exc.code, int):
                        exit_code = 0 if exc.code is None else exc.code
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
            _restore()
        except KeyboardInterrupt:
            exit_code = 130
            _restore()
        if was_cancelled and exit_code == 0:
            exit_code = 130

    def _send_done(code: int) -> None:
        write_frame({"id": req_id, "type": "done", "exit_code": code, "stdout": stdout_buf.getvalue(), "stderr": stderr_writer.getvalue()})

    try:
        stderr_writer.flush_trailing()
        _send_done(int(exit_code))
    except KeyboardInterrupt:
        _send_done(130)


def _serve_stdio() -> int:
    signal.signal(signal.SIGINT, signal.default_int_handler)
    real_stdin, real_stdout, real_stderr = sys.stdin, sys.stdout, sys.stderr
    write_lock, tracker = threading.Lock(), _CancelTracker()
    exec_queue: queue.Queue[dict | None] = queue.Queue()

    def write_frame(frame: dict) -> None:
        line = _encode_frame(frame)
        with write_lock:
            real_stdout.write(line)
            real_stdout.flush()

    _warmup_runtime()
    write_frame({"inferyard_worker": 1, "pid": os.getpid()})

    def _reader() -> None:
        try:
            while raw := real_stdin.readline():
                text = raw.strip()
                if not text:
                    continue
                try:
                    msg = json.loads(text)
                except ValueError:
                    continue
                if isinstance(msg, dict):
                    if msg.get("op") == "exec":
                        exec_queue.put(msg)
                    elif msg.get("op") == "cancel":
                        tracker.request_cancel(msg.get("id"))
        except OSError:
            pass
        finally:
            tracker.cancel_active()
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


def _iter_socket_messages(conn: socket.socket, buf: bytearray, chunk_size: int) -> Iterator[dict]:
    while True:
        while b"\n" in buf:
            idx = buf.index(b"\n")
            text = bytes(buf[:idx]).strip().decode("utf-8", errors="replace")
            del buf[: idx + 1]
            if not text:
                continue
            msg = json.loads(text)
            if isinstance(msg, dict):
                yield msg
        chunk = conn.recv(chunk_size)
        if not chunk:
            return
        buf.extend(chunk)


def _take_spawn_lock_fd() -> int | None:
    raw = os.environ.pop("INFERYARD_DAEMON_LOCK_FD", None)
    if raw is None:
        return None
    try:
        fd = int(raw)
        if fd < 0:
            return None
        os.set_inheritable(fd, False)
        return fd
    except (ValueError, OSError):
        return None


def _serve_daemon_socket(sock_path: Path, idle_timeout: float) -> int:
    spawn_lock_fd = _take_spawn_lock_fd()

    def _release_spawn_lock() -> None:
        nonlocal spawn_lock_fd
        if spawn_lock_fd is not None:
            fd, spawn_lock_fd = spawn_lock_fd, None
            with suppress(OSError):
                os.close(fd)

    if not hasattr(socket, "AF_UNIX"):
        _release_spawn_lock()
        return 2
    signal.signal(signal.SIGINT, signal.default_int_handler)
    server: socket.socket | None = None
    tmp_sock: Path | None = None
    bound_ino: int | None = None
    try:
        sock_dir = sock_path.parent
        sock_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        st = sock_dir.lstat()
        if not stat.S_ISDIR(st.st_mode) or (hasattr(os, "getuid") and st.st_uid != os.getuid()):
            return 2
        os.chmod(sock_dir, 0o700)
        _warmup_runtime()

        tmp_sock = sock_dir / f".bind-{os.getpid()}-{uuid.uuid4().hex[:8]}.sock"
        server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        old_umask = os.umask(0o177)
        try:
            server.bind(str(tmp_sock))
        finally:
            os.umask(old_umask)
        os.chmod(tmp_sock, 0o600)
        server.listen(2)
        os.replace(tmp_sock, sock_path)
        bound_ino = sock_path.lstat().st_ino
        _release_spawn_lock()
        server.settimeout(1.0)
        real_stdout, real_stderr, last_active = sys.stdout, sys.stderr, time.monotonic()

        while True:
            if time.monotonic() - last_active >= idle_timeout:
                return 0
            try:
                if sock_path.lstat().st_ino != bound_ino:
                    return 0
            except OSError:
                return 0
            try:
                conn, _ = server.accept()
            except (TimeoutError, KeyboardInterrupt):
                continue
            except OSError:
                return 0

            with conn:
                conn.settimeout(5.0)
                write_lock, tracker = threading.Lock(), _CancelTracker()

                def send_conn_frame(
                    frame: dict, _conn: socket.socket = conn, _lk: threading.Lock = write_lock
                ) -> None:
                    raw = _encode_frame(frame).encode("utf-8")
                    with _lk:
                        with suppress(OSError):
                            _conn.sendall(raw)

                send_conn_frame({"inferyard_worker": 1, "pid": os.getpid()})
                buf = bytearray()
                req: dict | None = None
                with suppress(OSError, ValueError):
                    for msg in _iter_socket_messages(conn, buf, 65536):
                        if msg.get("op") == "exec":
                            req = msg
                            break
                        if msg.get("op") == "cancel":
                            tracker.request_cancel(msg.get("id"))

                if req is not None:
                    def _cancel_reader(
                        _conn: socket.socket = conn, _buf: bytearray = buf,
                        _tracker: _CancelTracker = tracker,
                    ) -> None:
                        try:
                            _conn.settimeout(None)
                            for m in _iter_socket_messages(_conn, _buf, 4096):
                                if m.get("op") == "cancel":
                                    _tracker.request_cancel(m.get("id"))
                        except (OSError, ValueError):
                            pass
                        finally:
                            _tracker.cancel_active()

                    cancel_thread = threading.Thread(
                        target=_cancel_reader, name="inferyard-daemon-cancel", daemon=True
                    )
                    cancel_thread.start()
                    try:
                        _execute_one_request(req, send_conn_frame, tracker, real_stdout, real_stderr)
                    finally:
                        with suppress(OSError):
                            conn.shutdown(socket.SHUT_RDWR)
                        cancel_thread.join(timeout=1.0)
                last_active = time.monotonic()
    finally:
        _release_spawn_lock()
        if server is not None:
            server.close()
        if tmp_sock is not None:
            with suppress(OSError):
                tmp_sock.unlink(missing_ok=True)
        if bound_ino is not None:
            with suppress(OSError):
                if sock_path.lstat().st_ino == bound_ino:
                    sock_path.unlink(missing_ok=True)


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
