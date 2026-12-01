import asyncio
import json
import socket
import sys
from datetime import datetime

import pytest

from inferyard.node.service_probe import (
    MEMORY_DELTA_THRESHOLD,
    apply_service_params,
    display_command,
    sanitize_extra_args,
)
from inferyard.node.service_supervisor import ServiceSupervisor


def _ephemeral_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
        listener.bind(("127.0.0.1", 0))
        return int(listener.getsockname()[1])


_FAKE_SERVER_CODE = """
import json, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
port = int(sys.argv[1])
host = sys.argv[2] if len(sys.argv) > 2 else "127.0.0.1"
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/health":
            self.send_response(200); self.end_headers(); self.wfile.write(b'{"status":"ok"}')
        elif self.path == "/v1/models":
            body = json.dumps({"data": [{"id": "qwen-served"}]}).encode()
            self.send_response(200); self.end_headers(); self.wfile.write(body)
        else:
            self.send_response(404); self.end_headers()
    def log_message(self, *args): pass
HTTPServer((host, port), H).serve_forever()
"""


def run(coroutine):
    return asyncio.run(coroutine)


def test_crash_records_exit_and_never_restarts(tmp_path):
    async def scenario():
        events = []

        async def event(name, data):
            events.append((name, data["status"]))

        supervisor = ServiceSupervisor(tmp_path, event_sink=event, probe_interval=0.05)
        port = _ephemeral_port()
        record = await supervisor.start(
            {
                "service_id": "crash",
                "plan": {
                    "argv": [sys.executable, "-c", "print('bye')"],
                    "environment": {},
                    "working_directory": str(tmp_path),
                    "endpoint": f"http://127.0.0.1:{port}",
                    "model_path": "model.gguf",
                    "family": "llama-cpp",
                    "context_size": 8192,
                },
            }
        )
        datetime.fromisoformat(record["started_at"])
        assert record["state"] == record["status"] in ("starting", "exited")
        assert record["endpoint_url"] == record["endpoint"] == f"http://127.0.0.1:{port}"
        assert record["model"] == "model.gguf"
        assert record["engine"] == "llama-cpp"
        for _ in range(100):
            if supervisor._record("crash")["status"] == "exited":
                break
            await asyncio.sleep(0.05)
        saved = supervisor._record("crash")
        assert saved["state"] == saved["status"] == "exited"
        assert saved["exit_code"] == 0
        assert saved["log_tail"] == ["bye"]
        assert saved["crashed"] is True
        assert supervisor.logs("crash") == {"service_id": "crash", "logs": "bye\n"}
        assert supervisor.processes["crash"].pid == record["pid"]
        assert len(supervisor.processes) == 1
        assert ("service.exited", "exited") in events
        receipt = json.loads((tmp_path / "services" / "crash" / "receipt.json").read_text())
        assert receipt["status"] == "exited"
        await supervisor.close()

    run(scenario())


def test_managed_port_ready_probe_and_stop_identity(tmp_path):
    async def scenario():
        events = []

        async def sink(name, data):
            events.append((name, data["status"]))

        supervisor = ServiceSupervisor(
            tmp_path, event_sink=sink, probe_interval=0.05, memory_interval=0.1
        )
        port = _ephemeral_port()
        record = await supervisor.start(
            {
                "service_id": "managed",
                "model_name": "Qwen 4B",
                "engine_name": "llama.cpp",
                "plan": {
                    "argv": [sys.executable, "-c", _FAKE_SERVER_CODE, str(port)],
                    "environment": {},
                    "working_directory": str(tmp_path),
                    "endpoint": f"http://127.0.0.1:{port}",
                },
            }
        )
        assert record["status"] == "starting"
        assert record["command"] == [sys.executable, "-c", _FAKE_SERVER_CODE, str(port)]
        assert not supervisor.allows_port(port, "managed")
        for _ in range(100):
            if supervisor._record("managed")["status"] == "running":
                break
            await asyncio.sleep(0.05)
        running = supervisor._record("managed")
        assert running["status"] == "running"
        assert running["served_model"] == "qwen-served"
        assert running["model_name"] == "Qwen 4B"
        assert running["engine_name"] == "llama.cpp"
        assert isinstance(running["memory_bytes"], int) and running["memory_bytes"] > 0
        assert supervisor.allows_port(port, "managed")
        assert not supervisor.allows_port(port, "other")
        assert not supervisor.allows_port(49999, "managed")
        stopped = await supervisor.stop("managed", timeout=0.5)
        assert stopped["status"] == "stopped"
        assert not supervisor.allows_port(port, "managed")
        assert all(name != "service.exited" for name, _ in events)
        await supervisor.close()

    run(scenario())


def test_stale_starting_and_running_receipts_sealed_on_load(tmp_path, monkeypatch):
    for sid, status in (("stale-run", "running"), ("stale-start", "starting")):
        service_dir = tmp_path / "services" / sid
        service_dir.mkdir(parents=True)
        record = {
            "service_id": sid,
            "pid": 4242,
            "start_ticks": 111,
            "port": 48857,
            "log_path": str(service_dir / "engine.log"),
            "status": status,
        }
        (service_dir / "receipt.json").write_text(json.dumps(record))
    monkeypatch.setattr("inferyard.node.service_supervisor.process_start_ticks", lambda pid: 222)
    supervisor = ServiceSupervisor(tmp_path)
    for sid in ("stale-run", "stale-start"):
        assert supervisor._record(sid)["status"] == "exited"
        assert supervisor._record(sid)["state"] == "exited"
        assert not supervisor.allows_port(48857, sid)
        saved = json.loads((tmp_path / "services" / sid / "receipt.json").read_text())
        assert saved["status"] == "exited"


def test_service_params_rewrite_and_validation(tmp_path):
    argv, ep = apply_service_params(
        ["llama-server", "--host", "127.0.0.1", "-ngl", "0", "-t", "4"],
        family="llama-cpp",
        lan_access=True,
        gpu_layers=-1,
        threads=8,
        extra_args=["--flash-attn"],
        port=48857,
        service_dir=tmp_path,
    )
    assert ep == "http://0.0.0.0:48857"
    assert "--host" in argv and argv[argv.index("--host") + 1] == "0.0.0.0"
    assert "--n-gpu-layers" in argv and argv[argv.index("--n-gpu-layers") + 1] == "-1"
    assert "--threads" in argv and argv[argv.index("--threads") + 1] == "8"
    assert "--flash-attn" in argv

    for bad_host in (["--host", "0.0.0.0"], ["--host", "::1"], ["--host", "localhost"]):
        with pytest.raises(ValueError, match="engine_host_not_loopback"):
            sanitize_extra_args(bad_host, lan_access=False)
    for bad_cred in (
        ["--api-key=secret"],
        ["--hf-token", "hf_123"],
        ["-hft", "hf_123"],
        ["--password", "pw"],
        ["--proxy=http://user:pass@example.com:8080"],
    ):
        with pytest.raises(ValueError, match="engine_credentials_forbidden"):
            sanitize_extra_args(bad_cred, lan_access=False)
    with pytest.raises(ValueError, match="invalid_extra_args"):
        sanitize_extra_args(["--port", "9999"], lan_access=False)


def test_display_command_withholds_argv_carrying_credentials():
    argv = ["llama-server", "-m", "/m.gguf", "--port", "8080"]
    assert display_command(argv) == argv
    for secret in (
        ["--api-key", "x"],
        ["--hf-token=x"],
        ["-m", "https://u:p@host/m.gguf"],
        ["-mu", "http://[::1/m.gguf"],
    ):
        assert display_command(["llama-server", *secret]) is None


def test_busy_port_rejected_before_spawning(tmp_path):
    import socket

    async def scenario():
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as holder:
            holder.bind(("127.0.0.1", 0))
            holder.listen(1)
            busy_port = holder.getsockname()[1]
            supervisor = ServiceSupervisor(tmp_path)
            with pytest.raises(ValueError, match="service_port_in_use"):
                await supervisor.start(
                    {
                        "service_id": "dup",
                        "plan": {
                            "argv": [sys.executable, "-c", "import time; time.sleep(5)"],
                            "environment": {},
                            "working_directory": str(tmp_path),
                            "endpoint": f"http://127.0.0.1:{busy_port}",
                        },
                    }
                )
            await supervisor.close()

    run(scenario())


def test_startup_timeout_exits_and_cleans_process(tmp_path):
    async def scenario():
        events = []

        async def sink(name, data):
            events.append((name, data["status"], data.get("error")))

        supervisor = ServiceSupervisor(
            tmp_path, event_sink=sink, ready_timeout=0.25, probe_interval=0.05
        )
        port = _ephemeral_port()
        hold_cmd = (
            "import socket, sys, time; s = socket.socket(); "
            "s.bind(('127.0.0.1', int(sys.argv[1]))); s.listen(1); time.sleep(30)"
        )
        await supervisor.start(
            {
                "service_id": "slow",
                "plan": {
                    "argv": [sys.executable, "-c", hold_cmd, str(port)],
                    "environment": {},
                    "working_directory": str(tmp_path),
                    "endpoint": f"http://127.0.0.1:{port}",
                },
            }
        )
        for _ in range(80):
            if supervisor._record("slow")["status"] == "exited":
                break
            await asyncio.sleep(0.05)
        saved = supervisor._record("slow")
        assert saved["status"] == "exited"
        assert saved["error"] == "startup_timeout"
        assert ("service.exited", "exited", "startup_timeout") in events
        await supervisor.close()

    run(scenario())


def test_memory_sampling_updates_snapshot_and_pushes_on_16mib_delta(tmp_path, monkeypatch):
    async def scenario():
        mem_events = []
        base = 100 * 1024 * 1024
        small_bump = base + 2 * 1024 * 1024
        big_bump = base + MEMORY_DELTA_THRESHOLD + 1024
        samples = iter([base, small_bump, big_bump])
        monkeypatch.setattr(
            "inferyard.node.service_supervisor.sample_process_tree_memory",
            lambda pid, ticks: next(samples, big_bump),
        )
        models_calls = 0

        def fake_served(port, timeout=1.5):
            nonlocal models_calls
            models_calls += 1
            return "" if models_calls == 1 else "late-model"

        monkeypatch.setattr("inferyard.node.service_probe.probe_served_model_once", fake_served)
        monkeypatch.setattr("inferyard.node.service_supervisor.probe_served_model_once", fake_served)

        async def sink(name, data):
            if name == "service.updated" and data.get("status") == "running":
                mem_events.append((data.get("memory_bytes"), data.get("served_model")))

        supervisor = ServiceSupervisor(
            tmp_path, event_sink=sink, probe_interval=0.05, memory_interval=0.05
        )
        port = _ephemeral_port()
        await supervisor.start(
            {
                "service_id": "mem",
                "plan": {
                    "argv": [sys.executable, "-c", _FAKE_SERVER_CODE, str(port)],
                    "environment": {},
                    "working_directory": str(tmp_path),
                    "endpoint": f"http://127.0.0.1:{port}",
                },
            }
        )
        for _ in range(80):
            rec = supervisor._record("mem")
            if rec.get("memory_bytes") == big_bump and rec.get("served_model") == "late-model":
                break
            await asyncio.sleep(0.05)
        await supervisor.stop("mem", timeout=0.5)
        await supervisor.close()
        assert supervisor._record("mem")["served_model"] == "late-model"
        assert supervisor._record("mem")["memory_bytes"] == big_bump
        assert any(m == big_bump for m, _ in mem_events)

    run(scenario())


def test_adopted_starting_service_resumes_readiness_probe(tmp_path):
    async def scenario():
        port = _ephemeral_port()
        proc = await asyncio.create_subprocess_exec(
            sys.executable, "-c", _FAKE_SERVER_CODE, str(port)
        )
        try:
            from inferyard.platforms.identity import process_start_ticks

            ticks = process_start_ticks(proc.pid)
            service_dir = tmp_path / "services" / "adopted"
            service_dir.mkdir(parents=True)
            (service_dir / "receipt.json").write_text(
                json.dumps(
                    {
                        "service_id": "adopted",
                        "pid": proc.pid,
                        "start_ticks": ticks,
                        "port": port,
                        "log_path": str(service_dir / "engine.log"),
                        "status": "starting",
                        "state": "starting",
                    }
                )
            )
            supervisor = ServiceSupervisor(tmp_path, probe_interval=0.05, memory_interval=0.1)
            for _ in range(80):
                if supervisor._record("adopted")["status"] == "running":
                    break
                await asyncio.sleep(0.05)
            assert supervisor._record("adopted")["status"] == "running"
            assert supervisor._record("adopted")["served_model"] == "qwen-served"
            await supervisor.stop("adopted", timeout=0.5)
            await supervisor.close()
        finally:
            if proc.returncode is None:
                proc.kill()
                await proc.wait()

    run(scenario())


def test_prepare_plan_resolves_engine_dir_without_installation_json(tmp_path, monkeypatch):
    engine_dir = tmp_path / "llama-cpp-prism"
    bin_path = engine_dir / "engine" / ("llama-server.exe" if __import__("os").name == "nt" else "llama-server")
    bin_path.parent.mkdir(parents=True)
    bin_path.write_text("#!/bin/sh\n", encoding="utf-8")
    model = tmp_path / "model.gguf"
    model.write_bytes(b"GGUF")

    captured = {}

    def fake_prepare(request):
        captured["installation"] = request.installation
        captured["engine_path"] = request.engine_path
        return {"argv": [str(request.engine_path)], "endpoint": "http://127.0.0.1:48857"}

    monkeypatch.setattr("inferyard.config.serve_plan.prepare", fake_prepare)
    supervisor = ServiceSupervisor(tmp_path)
    supervisor._prepare_plan(
        {"engine_path": str(engine_dir), "model_path": str(model)},
        tmp_path / "svc",
        48857,
    )
    assert captured["installation"] is None
    assert captured["engine_path"] == bin_path


def test_prepare_plan_prefers_runtime_receipt_and_engine_prepare_json(tmp_path, monkeypatch):
    model = tmp_path / "model.gguf"
    model.write_bytes(b"GGUF")

    # 1. Directory with runtime-receipt.json passes runtime_receipt so CUDA -ngl 999 is preserved.
    cuda_dir = tmp_path / "cuda-pkg"
    (cuda_dir / "engine").mkdir(parents=True)
    (cuda_dir / "engine" / "llama-server.exe").write_bytes(b"exe")
    receipt = cuda_dir / "runtime-receipt.json"
    receipt.write_text("{}", encoding="utf-8")

    captured = {}

    def fake_prepare(request):
        captured["installation"] = request.installation
        captured["engine_path"] = request.engine_path
        captured["runtime_receipt"] = request.runtime_receipt
        return {"argv": ["llama-server"], "endpoint": "http://127.0.0.1:48857"}

    monkeypatch.setattr("inferyard.config.serve_plan.prepare", fake_prepare)
    supervisor = ServiceSupervisor(tmp_path)
    supervisor._prepare_plan(
        {"engine_path": str(cuda_dir), "model_path": str(model)},
        tmp_path / "svc1",
        48857,
    )
    assert captured["installation"] is None
    assert captured["engine_path"] is None
    assert captured["runtime_receipt"] == receipt

    # 1b. Passing the scanned binary path inside a CUDA package also preserves runtime-receipt.json.
    supervisor._prepare_plan(
        {"engine": str(cuda_dir / "engine" / "llama-server.exe"), "model_path": str(model)},
        tmp_path / "svc1b",
        48857,
    )
    assert captured["installation"] is None
    assert captured["engine_path"] is None
    assert captured["runtime_receipt"] == receipt

    # 2. Directory with engine-prepare.json uses recorded nested binary path.
    nested_dir = tmp_path / "nested-pkg"
    nested_bin = nested_dir / "bin" / "llama-server"
    nested_bin.parent.mkdir(parents=True)
    nested_bin.write_text("#!/bin/sh\n", encoding="utf-8")
    (nested_dir / "engine-prepare.json").write_text(
        json.dumps({"engine": str(nested_bin)}), encoding="utf-8"
    )
    supervisor._prepare_plan(
        {"engine_path": str(nested_dir), "model_path": str(model)},
        tmp_path / "svc2",
        48857,
    )
    assert captured["installation"] is None
    assert captured["runtime_receipt"] is None
    assert captured["engine_path"] == nested_bin


def test_auto_port_skips_starting_service_and_missing_rss_returns_none(tmp_path, monkeypatch):
    import psutil

    from inferyard.node.service_probe import sample_process_tree_memory

    class DeniedProc:
        pid = 123

        def children(self, recursive=True):
            return []

        def memory_info(self):
            raise psutil.AccessDenied(123)

    monkeypatch.setattr("inferyard.node.service_probe.process_start_ticks", lambda pid: 777)
    monkeypatch.setattr("inferyard.node.service_probe.psutil.Process", lambda pid: DeniedProc())
    assert sample_process_tree_memory(123, 777) is None
    monkeypatch.undo()

    async def scenario():
        supervisor = ServiceSupervisor(tmp_path, ready_timeout=5.0, probe_interval=0.2)
        s1 = await supervisor.start(
            {
                "service_id": "s1",
                "plan": {
                    "argv": [sys.executable, "-c", "import time; time.sleep(30)"],
                    "environment": {},
                    "working_directory": str(tmp_path),
                },
            }
        )
        s2 = await supervisor.start(
            {
                "service_id": "s2",
                "plan": {
                    "argv": [sys.executable, "-c", "import time; time.sleep(30)"],
                    "environment": {},
                    "working_directory": str(tmp_path),
                },
            }
        )
        assert s1["port"] != s2["port"]
        await supervisor.stop("s1", timeout=0.2)
        await supervisor.stop("s2", timeout=0.2)
        await supervisor.close()

    run(scenario())
