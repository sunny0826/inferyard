"""Ultra-lightweight Unix-socket thin client for the local auto-expiring CLI warm daemon.

Top-level imports MUST stay restricted to tiny C/builtin stdlib modules:
os, sys, socket, json, signal, stat, errno — never argparse/asyncio/psutil/httpx!
"""

from __future__ import annotations

import errno
import json
import os
import signal
import socket
import stat
import sys
import zlib

_BYPASS_COMMANDS = frozenset(
    {
        "mcp",
        "worker",
        "join",
        "agent",
        "matrix",
        "-h",
        "--help",
        "-V",
        "--version",
        "--versions",
        "--schema",
    }
)
_STDERR_EVENT_PREFIX = "\x1eINFERYARD_EVENT:"


def should_use_daemon(argv: list[str]) -> bool:
    if not argv or not hasattr(socket, "AF_UNIX") or os.name == "nt":
        return False
    if os.environ.get("INFERYARD_NO_DAEMON") == "1":
        return False
    if "PYTEST_CURRENT_TEST" in os.environ and os.environ.get("INFERYARD_USE_DAEMON") != "1":
        return False
    if argv[0] in _BYPASS_COMMANDS or argv[0].startswith("-"):
        return False
    return "-h" not in argv and "--help" not in argv


def _pythonpath_signature() -> str:
    py_path = os.environ.get("PYTHONPATH", "")
    no_user = os.environ.get("PYTHONNOUSERSITE", "")
    safe_path = os.environ.get("PYTHONSAFEPATH", "")
    if not py_path and not no_user and not safe_path:
        return ""
    parts = [f"pp={py_path}", f"nu={no_user}", f"sp={safe_path}"]
    for raw_entry in py_path.split(os.pathsep) if py_path else ():
        entry_abs = os.path.abspath(raw_entry) if raw_entry else os.getcwd()
        try:
            dir_st = os.stat(entry_abs)
            parts.append(f"d:{entry_abs}:{dir_st.st_dev}:{dir_st.st_ino}")
        except OSError:
            parts.append(f"d:{entry_abs}:missing")
            continue
        for hook in ("sitecustomize.py", "usercustomize.py"):
            hook_path = os.path.join(entry_abs, hook)
            try:
                hst = os.stat(hook_path)
                parts.append(f"h:{hook}:{hst.st_ino}:{hst.st_size}:{hst.st_mtime_ns}")
            except OSError:
                continue
    return "|".join(parts)


def compute_source_fingerprint(pkg_root: str | None = None) -> str:
    """Compute a fast (<1.2 ms) fingerprint over sys.executable + inferyard .py count & mtimes."""
    root = os.path.abspath(
        pkg_root if pkg_root is not None else os.path.join(os.path.dirname(__file__), "..")
    )
    try:
        exe_st = os.stat(sys.executable)
        exe_sig = (exe_st.st_ino, exe_st.st_size, exe_st.st_mtime_ns)
    except OSError:
        exe_sig = (0, 0, 0)

    count = 0
    max_mtime = 0
    total_size = 0
    order_independent_mix = 0
    stack = [root]
    while stack:
        current = stack.pop()
        try:
            with os.scandir(current) as entries:
                for entry in entries:
                    name = entry.name
                    if name == "__pycache__" or name.startswith("."):
                        continue
                    if entry.is_dir(follow_symlinks=False):
                        stack.append(entry.path)
                    elif name.endswith(".py"):
                        st = entry.stat(follow_symlinks=False)
                        count += 1
                        total_size += st.st_size
                        if st.st_mtime_ns > max_mtime:
                            max_mtime = st.st_mtime_ns
                        item_h = (
                            ((st.st_ino ^ st.st_mtime_ns ^ (st.st_size << 17)) * 0x100000001B3)
                            & 0xFFFFFFFFFFFFFFFF
                        )
                        order_independent_mix = (order_independent_mix + item_h) & 0xFFFFFFFFFFFFFFFF
        except OSError:
            continue

    env_sig = _pythonpath_signature()
    summary = (
        f"{sys.executable}|{root}|{exe_sig[0]}:{exe_sig[1]}:{exe_sig[2]}:"
        f"{count}:{max_mtime}:{total_size}:{order_independent_mix}|{env_sig}"
    ).encode("utf-8")
    hi = zlib.crc32(summary)
    lo = zlib.crc32(summary, 0x9E3779B9)
    return f"{((hi << 32) | lo) ^ order_independent_mix:016x}"


def _resolve_socket_path(fingerprint: str) -> str | None:
    uid = os.getuid() if hasattr(os, "getuid") else 0
    raw_tmp = os.environ.get("INFERYARD_DAEMON_DIR") or os.environ.get("TMPDIR") or "/tmp"
    base_tmp = raw_tmp.rstrip("/") or "/tmp"
    daemon_dir = f"{base_tmp}/inferyard-d-{uid}"
    sock_path = f"{daemon_dir}/w-{fingerprint}.sock"
    if len(sock_path.encode("utf-8")) >= 96 and not os.environ.get("INFERYARD_DAEMON_DIR"):
        daemon_dir = f"/tmp/inferyard-d-{uid}"
        sock_path = f"{daemon_dir}/w-{fingerprint}.sock"
    try:
        if not os.path.exists(daemon_dir):
            os.mkdir(daemon_dir, 0o700)
        st = os.lstat(daemon_dir)
        if not stat.S_ISDIR(st.st_mode) or st.st_uid != uid:
            return None
        if stat.S_IMODE(st.st_mode) != 0o700:
            os.chmod(daemon_dir, 0o700)
    except OSError:
        return None
    return sock_path


def _spawn_daemon_background(sock_path: str) -> None:
    import fcntl
    import subprocess

    daemon_dir = os.path.dirname(sock_path)
    active_name = os.path.basename(sock_path)
    lock_path = f"{sock_path}.spawn.lock"
    lock_fd = -1
    try:
        lock_fd = os.open(lock_path, os.O_RDWR | os.O_CREAT | getattr(os, "O_NOFOLLOW", 0), 0o600)
        fcntl.flock(lock_fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        if lock_fd >= 0:
            os.close(lock_fd)
        return
    try:
        # Clean stale sockets from older source fingerprints in the same private directory.
        try:
            with os.scandir(daemon_dir) as it:
                for entry in it:
                    if (
                        entry.name.startswith("w-")
                        and entry.name.endswith(".sock")
                        and entry.name != active_name
                    ):
                        try:
                            os.unlink(entry.path)
                        except OSError:
                            pass
        except OSError:
            pass
        idle = os.environ.get("INFERYARD_DAEMON_IDLE_SECONDS", "180")
        clean_env = {
            k: v
            for k, v in os.environ.items()
            if k
            in (
                "PATH",
                "HOME",
                "TMPDIR",
                "USER",
                "LANG",
                "LC_ALL",
                "PYTHONPATH",
                "PYTHONNOUSERSITE",
                "PYTHONSAFEPATH",
                "VIRTUAL_ENV",
            )
        }
        subprocess.Popen(
            [
                sys.executable,
                "-c",
                "import sys; from inferyard.cli.worker_server import serve_daemon_main; sys.exit(serve_daemon_main())",
                sock_path,
                str(idle),
            ],
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            env=clean_env,
            start_new_session=True,
            close_fds=True,
        )
    except OSError:
        pass
    finally:
        try:
            fcntl.flock(lock_fd, fcntl.LOCK_UN)
        except OSError:
            pass
        os.close(lock_fd)


def _readline_sock(sock: socket.socket, buf: bytearray) -> bytes | None:
    while b"\n" not in buf:
        try:
            chunk = sock.recv(65536)
        except InterruptedError:
            continue
        if not chunk:
            return None
        buf.extend(chunk)
    idx = buf.index(b"\n")
    line = bytes(buf[:idx])
    del buf[: idx + 1]
    return line


def try_daemon_exec(argv: list[str] | None = None) -> int | None:
    """Execute via warm local daemon if idle; otherwise trigger background warmup & return None."""
    args = sys.argv[1:] if argv is None else list(argv)
    if not should_use_daemon(args):
        return None
    fp = compute_source_fingerprint()
    sock_path = _resolve_socket_path(fp)
    if sock_path is None:
        return None

    client = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    buf = bytearray()
    try:
        client.settimeout(0.025)
        try:
            client.connect(sock_path)
        except OSError as exc:
            client.close()
            if exc.errno in (errno.ENOENT, errno.ECONNREFUSED, errno.ENOTSOCK):
                _spawn_daemon_background(sock_path)
            return None

        # Read immediate handshake; if daemon is busy with another request, timeout fast & fallback.
        try:
            hello_raw = _readline_sock(client, buf)
        except TimeoutError, OSError:
            client.close()
            return None
        if not hello_raw:
            client.close()
            return None
        try:
            hello = json.loads(hello_raw.decode("utf-8"))
        except ValueError:
            client.close()
            return None
        if not isinstance(hello, dict) or hello.get("inferyard_worker") != 1:
            client.close()
            return None

        client.settimeout(None)
    except (OSError, ValueError):
        try:
            client.close()
        except OSError:
            pass
        return None

    def _silence_broken_stream(stream) -> None:
        try:
            devnull = os.open(os.devnull, os.O_WRONLY)
            try:
                os.dup2(devnull, stream.fileno())
            finally:
                os.close(devnull)
        except OSError, AttributeError, ValueError:
            pass

    def _safe_write(stream, text: str) -> None:
        if not text:
            return
        try:
            stream.write(text)
            stream.flush()
        except BrokenPipeError:
            _silence_broken_stream(stream)
        except OSError as exc:
            if exc.errno != errno.EPIPE:
                raise
            _silence_broken_stream(stream)

    stream_events = os.environ.get("INFERYARD_STDERR_EVENTS") == "1"
    req_payload = (
        json.dumps(
            {
                "id": 1,
                "op": "exec",
                "argv": args,
                "cwd": os.getcwd(),
                "env": dict(os.environ),
                "stream_events": stream_events,
            },
            ensure_ascii=False,
            separators=(",", ":"),
        )
        + "\n"
    ).encode("utf-8")

    intercept_sigs = [signal.SIGINT, signal.SIGTERM]
    if hasattr(signal, "SIGHUP"):
        intercept_sigs.append(signal.SIGHUP)
    installed_handlers: dict[signal.Signals, object] = {}
    cancel_exit_code: int | None = None

    def _forward_term(signum, _frame):
        nonlocal cancel_exit_code
        if cancel_exit_code is None:
            cancel_exit_code = 128 + int(signum)
        try:
            client.sendall(b'{"id":1,"op":"cancel"}\n')
        except OSError:
            pass

    for sig in intercept_sigs:
        prev = signal.getsignal(sig)
        if prev != signal.SIG_IGN:
            installed_handlers[sig] = prev
            signal.signal(sig, _forward_term)

    submitted = False
    try:
        try:
            client.sendall(req_payload)
            submitted = True
        except OSError:
            return cancel_exit_code if cancel_exit_code is not None else None

        while True:
            line = _readline_sock(client, buf)
            if line is None:
                if cancel_exit_code is not None:
                    return cancel_exit_code
                _safe_write(sys.stderr, "daemon connection closed before completion\n")
                return 4
            frame = json.loads(line.decode("utf-8", errors="replace"))
            kind = frame.get("type")
            if kind == "stderr":
                _safe_write(sys.stderr, frame.get("line", "") + "\n")
            elif kind == "event" and stream_events:
                ev_json = json.dumps(
                    frame.get("event"), ensure_ascii=False, separators=(",", ":")
                )
                _safe_write(sys.stderr, f"{_STDERR_EVENT_PREFIX}{ev_json}\n")
            elif kind == "done":
                _safe_write(sys.stdout, frame.get("stdout", ""))
                code = int(frame.get("exit_code", 0))
                if cancel_exit_code is not None and code == 130:
                    return cancel_exit_code
                return code
    except (OSError, ValueError):
        if not submitted:
            return cancel_exit_code if cancel_exit_code is not None else None
        if cancel_exit_code is not None:
            return cancel_exit_code
        _safe_write(sys.stderr, "daemon communication error after submission\n")
        return 4
    finally:
        for sig, prev in installed_handlers.items():
            try:
                signal.signal(sig, prev)
            except (OSError, ValueError):
                pass
        try:
            client.close()
        except OSError:
            pass
