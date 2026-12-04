"""Regression tests for warm daemon SIGHUP/nohup semantics and macOS short-trial evidence."""

from __future__ import annotations

import json
import os
import shutil
import signal
import socket
import subprocess
import sys
import threading
import time
import uuid
from pathlib import Path

import pytest

from inferyard.cli._daemon_client import compute_source_fingerprint
from tests.unit.test_worker_and_daemon import INFERYARD_BIN


def _shebang_python(script: Path) -> str:
    lines = script.read_text(encoding="utf-8", errors="ignore").splitlines()
    if lines and lines[0].startswith("#!"):
        tokens = lines[0][2:].strip().split()
        if tokens:
            if Path(tokens[0]).name == "env" and len(tokens) > 1:
                resolved = shutil.which(tokens[1])
                if resolved:
                    return resolved
            elif Path(tokens[0]).name.startswith("python"):
                return tokens[0]
    return sys.executable


@pytest.mark.skipif(os.name == "nt", reason="POSIX SIGHUP / nohup daemon signal semantics")
def test_warm_daemon_sighup_cancels_foreground_but_preserves_nohup_sig_ign() -> None:
    # Compute the exact fingerprint for INFERYARD_BIN's shebang interpreter.
    fp = subprocess.check_output(
        [
            _shebang_python(INFERYARD_BIN),
            "-c",
            "from inferyard.cli._daemon_client import compute_source_fingerprint; print(compute_source_fingerprint())",
        ],
        text=True,
    ).strip() or compute_source_fingerprint()

    short_dir = Path(f"/tmp/iy-hup-{os.getuid()}-{uuid.uuid4().hex[:8]}")
    daemon_dir = short_dir / f"inferyard-d-{os.getuid()}"
    daemon_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
    sock_path = daemon_dir / f"w-{fp}.sock"

    srv_ready = threading.Event()
    exec_ready = threading.Event()
    stop_srv = threading.Event()
    cancels_seen: list[int] = []

    def _mock_daemon() -> None:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as srv:
            srv.bind(str(sock_path))
            srv.listen(4)
            srv.settimeout(0.1)
            srv_ready.set()
            while not stop_srv.is_set():
                try:
                    conn, _ = srv.accept()
                except TimeoutError:
                    continue
                with conn:
                    conn.sendall((json.dumps({"inferyard_worker": 1, "pid": os.getpid()}) + "\n").encode())
                    buf = b""
                    closed = False
                    while not stop_srv.is_set() and not closed:
                        chunk = conn.recv(4096)
                        if not chunk:
                            break
                        buf += chunk
                        while b"\n" in buf:
                            raw, buf = buf.split(b"\n", 1)
                            msg = json.loads(raw.decode())
                            if msg.get("op") == "exec":
                                exec_ready.set()
                            elif msg.get("op") == "cancel":
                                cancels_seen.append(int(msg["id"]))
                                conn.sendall(b'{"id":1,"type":"done","exit_code":130,"stdout":""}\n')
                                closed = True
                                break

    srv_thread = threading.Thread(target=_mock_daemon, daemon=True)
    srv_thread.start()
    assert srv_ready.wait(timeout=3.0)
    env = {
        **os.environ,
        "INFERYARD_USE_DAEMON": "1",
        "INFERYARD_DAEMON_DIR": str(short_dir),
    }
    env.pop("INFERYARD_NO_DAEMON", None)

    try:
        # 1. Foreground client with default SIGHUP (SIG_DFL) forwards cancel -> exits 129
        exec_ready.clear()
        fg = subprocess.Popen(
            [str(INFERYARD_BIN), "bundles", "verify"],
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            preexec_fn=lambda: signal.signal(signal.SIGHUP, signal.SIG_DFL),
        )
        assert exec_ready.wait(timeout=3.0)
        fg.send_signal(signal.SIGHUP)
        assert fg.wait(timeout=3.0) == 128 + int(signal.SIGHUP)
        assert len(cancels_seen) == 1

        # 2. nohup client inheriting SIGHUP=SIG_IGN ignores SIGHUP, then cancels on SIGTERM -> 143
        exec_ready.clear()
        bg = subprocess.Popen(
            [str(INFERYARD_BIN), "bundles", "verify"],
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            preexec_fn=lambda: signal.signal(signal.SIGHUP, signal.SIG_IGN),
        )
        assert exec_ready.wait(timeout=3.0)
        bg.send_signal(signal.SIGHUP)
        time.sleep(0.15)
        assert bg.poll() is None and len(cancels_seen) == 1
        bg.send_signal(signal.SIGTERM)
        assert bg.wait(timeout=3.0) == 128 + int(signal.SIGTERM)
        assert len(cancels_seen) == 2
    finally:
        stop_srv.set()
        srv_thread.join(timeout=2.0)
        shutil.rmtree(short_dir, ignore_errors=True)


@pytest.mark.skipif(sys.platform != "darwin", reason="Darwin SMC safety & schedule completeness")
def test_darwin_safety_guard_include_thermal_records_live_smc_samples() -> None:
    from inferyard.platforms.sensors_macos import MacSensors
    from inferyard.runtime.safety import SafetyGuard

    policy = {"check_environment": False, "max_external_cpu_percent": None}
    guard = SafetyGuard(policy, {"conditions": {}}, lambda: {})
    if not MacSensors().sources:
        pytest.skip("no AppleSMC temperature sensors on host")
    guard.check(periodic=False, include_thermal=False)
    assert guard.last is not None and guard.last["temperature_samples"] == []
    guard.check(periodic=False, include_thermal=True)
    assert len(guard.last["temperature_samples"]) > 0
