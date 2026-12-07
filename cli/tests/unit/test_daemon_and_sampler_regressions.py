"""Regression tests for warm daemon SIGHUP/nohup semantics and macOS short-trial evidence."""

from __future__ import annotations

import asyncio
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
from types import SimpleNamespace

import pytest

from inferyard.application.types import CommandResult
from inferyard.cli._daemon_client import compute_source_fingerprint
from inferyard.node import job_context_speed
from inferyard.platforms import macos_gpu_iokit
from tests.factories import FakeSupervisor, write_json
from tests.unit.test_worker_and_daemon import INFERYARD_BIN


def _shebang_python(script: Path) -> str:
    lines = script.read_text(encoding="utf-8", errors="ignore").splitlines()
    if lines and lines[0].startswith("#!"):
        tokens = lines[0][2:].strip().split()
        if tokens:
            if Path(tokens[0]).name == "env" and len(tokens) > 1:
                return shutil.which(tokens[1]) or sys.executable
            if Path(tokens[0]).name.startswith("python"):
                return tokens[0]
            if Path(tokens[0]).name == "sh" and len(lines) > 1 and lines[1].startswith("'''exec' "):
                import shlex

                exec_tokens = shlex.split(lines[1].removeprefix("'''exec' "))
                if exec_tokens and Path(exec_tokens[0]).name.startswith("python"):
                    return exec_tokens[0]
    return sys.executable


@pytest.mark.skipif(os.name == "nt", reason="POSIX SIGHUP / nohup daemon signal semantics")
def test_warm_daemon_sighup_cancels_foreground_but_preserves_nohup_sig_ign() -> None:
    fp = subprocess.check_output(
        [_shebang_python(INFERYARD_BIN), "-c", "from inferyard.cli._daemon_client import compute_source_fingerprint; print(compute_source_fingerprint())"],
        text=True,
    ).strip() or compute_source_fingerprint()

    short_dir = Path(f"/tmp/iy-hup-{os.getuid()}-{uuid.uuid4().hex[:8]}")
    daemon_dir = short_dir / f"inferyard-d-{os.getuid()}"
    daemon_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
    sock_path = daemon_dir / f"w-{fp}.sock"
    srv_ready, exec_ready, stop_srv = threading.Event(), threading.Event(), threading.Event()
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
                    buf, closed = b"", False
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
    env = {**os.environ, "INFERYARD_USE_DAEMON": "1", "INFERYARD_DAEMON_DIR": str(short_dir)}
    env.pop("INFERYARD_NO_DAEMON", None)

    def _spawn(hup_handler):
        exec_ready.clear()
        proc = subprocess.Popen(
            [str(INFERYARD_BIN), "bundles", "verify"], env=env,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
            preexec_fn=lambda: signal.signal(signal.SIGHUP, hup_handler),
        )
        assert exec_ready.wait(timeout=3.0)
        return proc

    try:
        fg = _spawn(signal.SIG_DFL)
        fg.send_signal(signal.SIGHUP)
        assert fg.wait(timeout=3.0) == 128 + int(signal.SIGHUP) and len(cancels_seen) == 1

        bg = _spawn(signal.SIG_IGN)
        bg.send_signal(signal.SIGHUP)
        time.sleep(0.15)
        assert bg.poll() is None and len(cancels_seen) == 1
        bg.send_signal(signal.SIGTERM)
        assert bg.wait(timeout=3.0) == 128 + int(signal.SIGTERM) and len(cancels_seen) == 2
    finally:
        stop_srv.set()
        srv_thread.join(timeout=2.0)
        shutil.rmtree(short_dir, ignore_errors=True)


@pytest.mark.skipif(sys.platform != "darwin", reason="Darwin SMC safety & schedule completeness")
def test_darwin_safety_guard_include_thermal_records_live_smc_samples() -> None:
    from inferyard.platforms.sensors_macos import MacSensors
    from inferyard.runtime.safety import SafetyGuard

    guard = SafetyGuard({"check_environment": False, "max_external_cpu_percent": None}, {"conditions": {}}, lambda: {})
    if not MacSensors().sources:
        pytest.skip("no AppleSMC temperature sensors on host")
    guard.check(periodic=False, include_thermal=False)
    assert guard.last is not None and guard.last["temperature_samples"] == []
    guard.check(periodic=False, include_thermal=True)
    assert len(guard.last["temperature_samples"]) > 0


def test_daemon_fingerprint_isolates_pythonpath_and_sitecustomize(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    for var in ("PYTHONPATH", "PYTHONNOUSERSITE", "PYTHONSAFEPATH"):
        monkeypatch.delenv(var, raising=False)
    fp_clean = compute_source_fingerprint()

    host_a = tmp_path / "host-a"
    host_a.mkdir()
    hook_a = host_a / "sitecustomize.py"
    hook_a.write_text("# v1\n", encoding="utf-8")
    monkeypatch.setenv("PYTHONPATH", str(host_a))
    fp_a1 = compute_source_fingerprint()
    hook_a.write_text("# v2-longer-payload\n", encoding="utf-8")
    fp_a2 = compute_source_fingerprint()
    shutil.rmtree(host_a)
    fp_deleted = compute_source_fingerprint()
    assert len({fp_clean, fp_a1, fp_a2, fp_deleted}) == 4

    shared, cwd_one, cwd_two = tmp_path / "shared", tmp_path / "cwd-one", tmp_path / "cwd-two"
    for d in (shared, cwd_one, cwd_two):
        d.mkdir()
    (cwd_two / "sitecustomize.py").write_text("# cwd hook\n", encoding="utf-8")
    monkeypatch.setenv("PYTHONPATH", f"{shared}{os.pathsep}")
    monkeypatch.chdir(cwd_one)
    fp_cwd_one = compute_source_fingerprint()
    monkeypatch.chdir(cwd_two)
    assert fp_cwd_one != compute_source_fingerprint()


def test_iokit_displays_treats_paravirtual_gpu_metal_plugin_as_unreported(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    rows = [
        {"model": "Paravirtual device", "IOClass": "AppleParavirtGPU", "MetalPluginName": "AppleParavirtGPUMetalIOGPUFamily", "gpu-core-count": None},
        {"model": "Apple M4 Pro", "IOClass": "AGXAcceleratorG16S", "MetalPluginName": "AGXMetalG16S", "gpu-core-count": 20},
    ]

    class _FakeIOKit:
        def __init__(self) -> None:
            self._idx = 0

        def IOServiceMatching(self, _name: bytes) -> int:
            return 1

        def IOServiceGetMatchingServices(self, _port: int, _match: int, it_ptr) -> int:
            it_ptr._obj.value = 10
            return 0

        def IOIteratorNext(self, _it: int) -> int:
            if self._idx >= len(rows):
                return 0
            self._idx += 1
            return self._idx

        def IOObjectRelease(self, _obj: int) -> int:
            return 0

    monkeypatch.setattr(macos_gpu_iokit, "_GPU_CACHE", {})
    monkeypatch.setattr(macos_gpu_iokit, "_load_frameworks", lambda: (SimpleNamespace(), _FakeIOKit()))
    monkeypatch.setattr(macos_gpu_iokit, "_search_property", lambda _c, _i, entry, prop: rows[entry - 1].get(prop))

    observed = macos_gpu_iokit.iokit_displays(unified_memory=True)
    assert observed is not None and observed["status"] == "observed"
    paravirt, real_m4 = observed["devices"]
    assert paravirt["metal_supported"] is None and paravirt["missing"].get("metal_supported") == "not_reported"
    assert real_m4["metal_supported"] is True and "metal_supported" not in real_m4["missing"]


def test_job_context_speed_preserves_run_limitation_over_empty_batch_read_error(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    cand = tmp_path / "candidate.toml"
    cand.write_text("", encoding="utf-8")
    plan_file = write_json(tmp_path / "plan.json", {})
    sup = FakeSupervisor(default_sid="svc-1", default_port=48857)

    monkeypatch.setattr(job_context_speed, "_prepare_speed_candidate_sync", lambda *_a: (cand, 48857))
    monkeypatch.setattr(job_context_speed, "_build_speed_service_plan", lambda _c: {})
    monkeypatch.setattr(job_context_speed, "wait_temp_service_ready", lambda *_a: asyncio.sleep(0))
    monkeypatch.setattr(job_context_speed, "process_start_ticks", lambda _pid: sup._ticks)
    monkeypatch.setattr(job_context_speed, "_bind_and_plan_speed_sync", lambda *_a: plan_file)

    async def _failing_executor(_req):
        return 2, CommandResult("run", "blocked", "incomplete", limitations=("metal_device_unavailable",))

    async def _noop_event(*_a) -> None:
        return None

    job_dir = tmp_path / "job"
    spec = {"model_name": "m", "engine_name": "e", "model_path": "/tmp/m.gguf", "engine_path": "/tmp/llama-server", "context_size": 65536}
    record = job_context_speed.build_initial_speed_record("job-1", job_dir, spec, queued=False)
    asyncio.run(
        job_context_speed.run_context_speed_job(
            job_dir=job_dir, spec=spec, record=record, supervisor=sup,
            executor=_failing_executor, exec_lock=asyncio.Lock(), save_fn=lambda _r: None, event_fn=_noop_event,
        )
    )
    assert record["state"] == "failed" and record["error"]["code"] == "metal_device_unavailable"
