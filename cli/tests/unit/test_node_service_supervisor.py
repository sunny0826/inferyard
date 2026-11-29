import asyncio
import json
import sys
from datetime import datetime

from inferyard.node.service_supervisor import ServiceSupervisor


def run(coroutine):
    return asyncio.run(coroutine)


def test_crash_records_exit_and_never_restarts(tmp_path):
    async def scenario():
        events = []

        async def event(name, data):
            events.append((name, data["status"]))

        supervisor = ServiceSupervisor(tmp_path, event_sink=event)
        record = await supervisor.start(
            {
                "service_id": "crash",
                "plan": {
                    "argv": [sys.executable, "-c", "print('bye')"],
                    "environment": {},
                    "working_directory": str(tmp_path),
                    "endpoint": "http://127.0.0.1:48857",
                    "model_path": "model.gguf",
                    "family": "llama-cpp",
                    "context_size": 8192,
                },
            }
        )
        datetime.fromisoformat(record["started_at"])
        assert record["state"] == record["status"] == "running"
        assert record["endpoint_url"] == record["endpoint"] == "http://127.0.0.1:48857"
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


def test_managed_port_and_stop_identity(tmp_path):
    async def scenario():
        events = []

        async def sink(name, data):
            events.append((name, data["status"]))

        supervisor = ServiceSupervisor(tmp_path, event_sink=sink)
        record = await supervisor.start(
            {
                "service_id": "managed",
                "plan": {
                    "argv": [sys.executable, "-c", "import time; time.sleep(60)"],
                    "environment": {},
                    "working_directory": str(tmp_path),
                    "endpoint": "http://127.0.0.1:48857",
                },
            }
        )
        assert record["status"] == "running"
        assert supervisor.allows_port(48857, "managed")
        assert not supervisor.allows_port(48857, "other")
        assert not supervisor.allows_port(49999, "managed")
        stopped = await supervisor.stop("managed", timeout=0.1)
        assert stopped["status"] == "stopped"
        assert not supervisor.allows_port(48857, "managed")
        assert all(name != "service.exited" for name, _ in events)
        await supervisor.close()

    run(scenario())


def test_stale_running_receipt_is_sealed_and_rejects_tunnel(tmp_path, monkeypatch):
    service_dir = tmp_path / "services" / "stale"
    service_dir.mkdir(parents=True)
    record = {
        "service_id": "stale",
        "pid": 4242,
        "start_ticks": 111,
        "port": 48857,
        "log_path": str(service_dir / "engine.log"),
        "status": "running",
    }
    (service_dir / "receipt.json").write_text(json.dumps(record))
    monkeypatch.setattr("inferyard.node.service_supervisor.process_start_ticks", lambda pid: 222)
    supervisor = ServiceSupervisor(tmp_path)
    assert supervisor._record("stale")["status"] == "exited"
    assert supervisor._record("stale")["state"] == "exited"
    assert not supervisor.allows_port(48857, "stale")
    saved = json.loads((service_dir / "receipt.json").read_text())
    assert saved["status"] == "exited"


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
