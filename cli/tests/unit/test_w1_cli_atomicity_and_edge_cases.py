"""Wave 1 CLI hardening tests: atomicity, telemetry, tunnel/agent, and P2 edge cases."""

from __future__ import annotations

import asyncio
import json
import os
import signal
import subprocess
import sys
import time
from pathlib import Path
from types import SimpleNamespace

import httpx
import pytest

from inferyard.adapters.local_engines.adapter import LocalEngineAdapter
from inferyard.adapters.prism import PrismAdapter
from inferyard.contracts.validation import json_bytes
from inferyard.errors import PreflightError
from inferyard.matrix import runner as matrix_runner
from inferyard.node import autostart, service_supervisor, tunnel
from inferyard.node._common import write_atomic_json
from inferyard.node.agent import NodeAgent
from inferyard.platforms import engine_fit_windows, memory_worker, telemetry
from inferyard.provisioning import engine_prepare, polystrata_runner
from inferyard.provisioning.preparation_io import PreparationError, sha256
from inferyard.provisioning.transfer_progress import ProgressEmitter
from inferyard.runtime.signals import install_termination_handler
from tests.factories import FakeHTTPClient, FakeHTTPResponse, tar_gz_bytes


def test_engine_prepare_atomic_staging_cleans_on_failure_and_remaps_ninfer(
    tmp_path: Path, monkeypatch
) -> None:
    url = "https://example.test/ninfer-v1.tar.gz"
    payload = tar_gz_bytes([("file", "bin/ninfer-serve", b"#!/bin/sh\nexit 0\n")])
    out_fail = tmp_path / "ninfer-fail"

    monkeypatch.setattr(
        engine_prepare, "_finalize_ninfer_bundle",
        lambda *_a, **_k: (_ for _ in ()).throw(RuntimeError("boom")),
    )
    with pytest.raises(RuntimeError, match="boom"):
        engine_prepare.prepare(url, out_fail, client=FakeHTTPClient({url: FakeHTTPResponse(payload)}))
    assert not out_fail.exists()
    assert [p for p in tmp_path.iterdir() if p.name.startswith(".engine-prepare-")] == []

    monkeypatch.undo()
    out_ok = tmp_path / "ninfer-ok"
    details = engine_prepare.prepare(url, out_ok, client=FakeHTTPClient({url: FakeHTTPResponse(payload)}))
    assert Path(details["out"]) == out_ok.resolve()
    inst = json.loads((out_ok / "installation.json").read_text(encoding="utf-8"))
    assert ".engine-prepare-" not in inst["executable"]
    assert inst["executable"].startswith(str(out_ok.resolve()))
    assert [p for p in tmp_path.iterdir() if p.name.startswith(".engine-prepare-")] == []


def test_bound_workers_fails_fast_on_corrupt_or_missing_binding(tmp_path: Path) -> None:
    assert telemetry.bound_workers({"endpoint": {"server_pid": 1}}) == ()
    with pytest.raises(PreflightError, match="local_engine_binding_invalid"):
        telemetry.bound_workers({"endpoint": {"binding_path": str(tmp_path / "missing.json")}})

    binding_file = tmp_path / "binding.json"
    good_raw = json_bytes({"service": {"workers": [{"pid": 200, "start_ticks": 55}]}})
    binding_file.write_bytes(good_raw)
    assert telemetry.bound_workers({
        "endpoint": {"server_pid": 100, "binding_path": str(binding_file), "binding_sha256": sha256(good_raw)}
    }) == ((200, 55),)

    with pytest.raises(PreflightError):
        telemetry.bound_workers({
            "endpoint": {"server_pid": 100, "binding_path": str(binding_file), "binding_sha256": "0" * 64}
        })

    bad_raw = json_bytes({"service": {"workers": "not-a-list"}})
    binding_file.write_bytes(bad_raw)
    with pytest.raises(PreflightError, match="local_engine_binding_invalid"):
        telemetry.bound_workers({
            "endpoint": {"server_pid": 100, "binding_path": str(binding_file), "binding_sha256": sha256(bad_raw)}
        })


def test_tunnel_timeout_agent_track_and_supervisor_reap(
    tmp_path: Path, monkeypatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setattr(tunnel, "TUNNEL_CONNECT_TIMEOUT", 0.02)

    async def slow_connect(*_a, **_kw):
        await asyncio.sleep(60)

    monkeypatch.setattr(asyncio, "open_connection", slow_connect)
    sup = SimpleNamespace(allows_port=lambda _p, _s: True)
    with pytest.raises(TimeoutError):
        asyncio.run(tunnel.open_tunnel(
            state_dir=tmp_path, hub="127.0.0.1:48860", stream_id="s1",
            target_port=8080, service_id=None, supervisor=sup,
        ))

    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["127.0.0.1:1"]})

    async def agent_scenario() -> None:
        agent = NodeAgent(tmp_path / "agent")
        unretrieved: list[dict] = []
        asyncio.get_running_loop().set_exception_handler(lambda _l, ctx: unretrieved.append(ctx))

        async def boom() -> None:
            raise RuntimeError("bg_explode")

        task = agent._track(boom())
        await asyncio.gather(task, return_exceptions=True)
        await asyncio.sleep(0)
        assert unretrieved == []

        stopped: list[str] = []
        agent.supervisor.list = lambda: [  # type: ignore[method-assign]
            {"service_id": "s-start", "status": "starting"},
            {"service_id": "s-run", "status": "running"},
        ]

        async def fake_stop(sid: str):
            stopped.append(sid)
            return {}

        agent.supervisor.stop = fake_stop  # type: ignore[method-assign]
        await agent.close(stop_services=True)
        assert stopped == ["s-start", "s-run"]

    asyncio.run(agent_scenario())
    assert "bg_explode" in capsys.readouterr().err

    waited = {"called": False, "killed": False}

    class FakeProc:
        pid = 12345
        returncode: int | None = None

        def kill(self) -> None:
            waited["killed"] = True

        async def wait(self) -> int:
            waited["called"] = True
            self.returncode = -9
            return -9

    async def fake_exec(*_a, **_kw):
        return FakeProc()

    monkeypatch.setattr(asyncio, "create_subprocess_exec", fake_exec)
    monkeypatch.setattr(
        service_supervisor, "process_start_ticks",
        lambda _p: (_ for _ in ()).throw(RuntimeError("tick_fail")),
    )
    sup2 = service_supervisor.ServiceSupervisor(tmp_path / "sup")
    with pytest.raises(RuntimeError, match="tick_fail"):
        asyncio.run(sup2.start({
            "plan": {"argv": [sys.executable, "-c", "pass"], "endpoint": "http://127.0.0.1:48991"},
            "port": 48991,
        }))
    assert waited == {"called": True, "killed": True}


def test_strict_json_attempt_dir_autostart_signals_timeouts_and_adapters(
    tmp_path: Path, monkeypatch
) -> None:
    with pytest.raises(ValueError):
        matrix_runner._write_json(tmp_path / "bad.json", {"x": float("nan")})
    with pytest.raises(ValueError):
        write_atomic_json(tmp_path / "bad2.json", {"x": float("inf")})

    attempts = tmp_path / "attempts"
    attempts.mkdir()
    (attempts / ".DS_Store").write_text("", encoding="utf-8")
    (attempts / "attempt-1").mkdir()
    (attempts / "attempt-3").mkdir()
    assert matrix_runner._attempt_dir(attempts) == attempts / "attempt-4"

    unit = autostart.systemd_unit(tmp_path / "dir 100% ok")
    assert "100%%" in unit and 'WorkingDirectory="' in unit
    with pytest.raises(ValueError, match="invalid systemd"):
        autostart.systemd_unit(Path("/tmp/bad\nline"))
    autostart.installation_marker(tmp_path, {"mode": "background_script"})
    assert json.loads((tmp_path / "autostart.json").read_text(encoding="utf-8"))["mode"] == "background_script"

    if os.name != "nt":
        sleeper = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        try:
            state = tmp_path / "linux-auto"
            state.mkdir()
            (state / "agent.pid").write_text(f"{sleeper.pid}\n", encoding="utf-8")
            (state / "start-agent.sh").write_text("#!/bin/sh\n", encoding="utf-8")
            autostart.AutostartManager(
                state, system="Linux", directories={"systemd": tmp_path / "sd", "fallback": state}
            ).uninstall(activate=True)
            assert sleeper.wait(timeout=5) != 0 and not (state / "agent.pid").exists()
        finally:
            if sleeper.poll() is None:
                sleeper.kill()
                sleeper.wait(timeout=2)

        def custom_handler(_signum, _frame):
            return None

        prev = signal.signal(signal.SIGTERM, custom_handler)
        try:
            async def sig_scenario() -> None:
                r1 = install_termination_handler()
                r2 = install_termination_handler()
                r1()
                r2()

            asyncio.run(sig_scenario())
            assert signal.getsignal(signal.SIGTERM) is custom_handler
        finally:
            signal.signal(signal.SIGTERM, prev)

    r_fd, w_fd = os.pipe()
    os.close(w_fd)
    slow_wait_proc = SimpleNamespace(
        pid=1, stdout=os.fdopen(r_fd, "rb"), stderr=None, poll=lambda: None,
        wait=lambda timeout=None: (_ for _ in ()).throw(subprocess.TimeoutExpired("setup.py", timeout or 5.0)),
    )
    monkeypatch.setattr(polystrata_runner.subprocess, "Popen", lambda *a, **k: slow_wait_proc)
    monkeypatch.setattr(polystrata_runner, "terminate_process_group", lambda *_a: None)
    with pytest.raises(PreparationError, match="polystrata_setup_timeout"):
        polystrata_runner.run_setup_process(
            tmp_path, Path(sys.executable), tmp_path / "data", system="Linux", family=None,
            model=None, context=None, backend=None, model_source=None, gguf_path=None,
            proxy_origin=None, timeout_seconds=5.0, emitter=ProgressEmitter(enabled=False),
        )

    class StubbornProc:
        def __init__(self):
            r, w = os.pipe()
            os.close(w)
            self.stdout = os.fdopen(r, "rb")
            self.kills = 0

        def poll(self):
            return None

        def terminate(self):
            pass

        def kill(self):
            self.kills += 1

        def wait(self, timeout=None):
            raise subprocess.TimeoutExpired("cmd", timeout or 0.2)

    stubborn = StubbornProc()
    with pytest.raises(OSError, match="memory_collector_failed"):
        memory_worker._collect_streaming(stubborn, time.monotonic() + 2.0)
    assert stubborn.kills == 1

    orig_os_name = memory_worker.os.name
    stubborn_nt = StubbornProc()
    monkeypatch.setattr(memory_worker.os, "name", "nt")
    try:
        with pytest.raises(OSError, match="memory_collector_failed"):
            memory_worker._collect_streaming(stubborn_nt, time.monotonic() + 2.0)
    finally:
        monkeypatch.setattr(memory_worker.os, "name", orig_os_name)
    assert stubborn_nt.kills == 1

    import ctypes

    from inferyard.platforms import macos_native

    orig_cdll = ctypes.CDLL

    def _win_cdll_none_reject(name: str | None, **_kw: object) -> object:
        if name is None:
            raise TypeError("LoadLibrary() argument 1 must be str, not None")
        raise OSError("missing library")

    monkeypatch.setattr(ctypes, "CDLL", _win_cdll_none_reject)
    try:
        assert macos_native.sysctl_int("hw.optional.arm64") is None
        assert macos_native.vm_available_bytes() is None
    finally:
        monkeypatch.setattr(ctypes, "CDLL", orig_cdll)

    stubborn2 = StubbornProc()
    monkeypatch.setattr(engine_fit_windows.subprocess, "Popen", lambda *a, **k: stubborn2)
    with pytest.raises(PreflightError, match="nvidia_temperature_query_timeout"):
        engine_fit_windows._read_temp_query("nvidia-smi")
    assert stubborn2.kills >= 2

    deadlines: list[float] = []
    local_adapter = LocalEngineAdapter("http://127.0.0.1:8080", binding_verifier=lambda _c: {"pid": 1, "start_ticks": 1})

    async def capture_bound(deadline: float):
        deadlines.append(deadline)
        return {"pid": 1, "start_ticks": 1}

    local_adapter._bound = capture_bound  # type: ignore[method-assign]

    async def check_loop_clock() -> None:
        try:
            loop = asyncio.get_running_loop()
            monkeypatch.setattr(loop, "time", lambda: 1234.5)
            await local_adapter.verify_service(10.0)
        finally:
            await local_adapter.close()

    asyncio.run(check_loop_clock())
    assert deadlines == [1244.5]

    monkeypatch.setattr("inferyard.adapters.prism.MAX_RESPONSE_BYTES", 32)
    adapter = PrismAdapter(
        "http://127.0.0.1:8080",
        transport=httpx.MockTransport(lambda _r: httpx.Response(200, content=b"{" + b"x" * 64 + b"}")),
    )

    async def run_prism():
        try:
            return await adapter.generate({"stream": False}, 1.0)
        finally:
            await adapter.close()

    res = asyncio.run(run_prism())
    assert res is not None and res["error_category"] == "response_too_large"


def test_threaded_streaming_silent_worker_deadline_reaps_before_close(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(memory_worker.os, "name", "nt")
    silent_proc = subprocess.Popen(
        [sys.executable, "-c", "import time; time.sleep(30)"],
        stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
    )
    t0 = time.monotonic()
    host, rows, trunc = memory_worker._collect_streaming(silent_proc, t0 + 0.15)
    elapsed = time.monotonic() - t0
    assert host is None and rows == [] and trunc == "deadline"
    assert elapsed < 3.0 and silent_proc.poll() is not None
    assert silent_proc.stdout is not None and silent_proc.stdout.closed
