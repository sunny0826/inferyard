"""Unit tests for the standalone NDJSON stdio NodeRPC bridge."""

from __future__ import annotations

import asyncio
import json
import os
import subprocess
import sys
from pathlib import Path

from inferyard.node.rpc_bridge import RPCBridge


def test_rpc_bridge_subprocess_model_roots_and_device_check(tmp_path: Path) -> None:
    state_dir = tmp_path / "bridge-state"
    state_dir.mkdir()
    proc = subprocess.Popen(
        [sys.executable, "-m", "inferyard.node.rpc_bridge", "--state-dir", str(state_dir)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    assert proc.stdin is not None and proc.stdout is not None and proc.stderr is not None
    try:
        proc.stdin.write(json.dumps({"id": "r1", "method": "node.model_roots_get", "params": {}}) + "\n")
        proc.stdin.write(json.dumps({"id": "r2", "method": "node.device_check", "params": {}}) + "\n")
        proc.stdin.flush()

        replies: dict[str, dict[str, object]] = {}
        while len(replies) < 2:
            line = proc.stdout.readline()
            assert line, proc.stderr.read()
            frame = json.loads(line)
            if "id" in frame:
                replies[str(frame["id"])] = frame
        proc.stdin.close()
        exit_code = proc.wait(timeout=15)
        stderr_out = proc.stderr.read()
        assert exit_code == 0, stderr_out
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait(timeout=5)

    assert set(replies) == {"r1", "r2"}
    assert "result" in replies["r1"] and isinstance(replies["r1"]["result"], dict)
    assert "primary_root" in replies["r1"]["result"]
    assert "result" in replies["r2"] and isinstance(replies["r2"]["result"], dict)


def test_rpc_bridge_cancellation_events_and_eof_preserves_services(tmp_path: Path) -> None:
    state_dir = tmp_path / "bridge-cancel"
    state_dir.mkdir()

    async def scenario() -> None:
        in_r, in_w = os.pipe()
        out_r, out_w = os.pipe()
        stdin_stream = os.fdopen(in_r, "r", encoding="utf-8")
        stdin_writer = os.fdopen(in_w, "w", encoding="utf-8")
        stdout_reader = os.fdopen(out_r, "r", encoding="utf-8")
        stdout_stream = os.fdopen(out_w, "w", encoding="utf-8")

        stopped_services: list[str] = []
        started = asyncio.Event()
        never_done = asyncio.Event()

        bridge = RPCBridge(state_dir, stdin=stdin_stream, stdout=stdout_stream)
        assert bridge.supervisor is not None
        bridge.supervisor.services["svc-keep"] = {
            "service_id": "svc-keep",
            "status": "running",
            "state": "running",
        }

        async def spy_stop(service_id: str, **_kw) -> dict[str, str]:
            stopped_services.append(service_id)
            return {"service_id": service_id, "status": "stopped"}

        bridge.supervisor.stop = spy_stop  # type: ignore[method-assign]
        real_call = bridge.rpc.call

        async def fake_call(method: str, params: dict[str, object]):
            if method == "test.slow":
                await bridge.emit("job.updated", {"job_id": "job-1", "state": "running"})
                started.set()
                await never_done.wait()
                return {"done": True}
            return await real_call(method, params)

        bridge.rpc.call = fake_call  # type: ignore[method-assign]
        run_task = asyncio.create_task(bridge.run())
        try:
            stdin_writer.write(json.dumps({"id": "slow-1", "method": "test.slow", "params": {}}) + "\n")
            stdin_writer.flush()
            await asyncio.wait_for(started.wait(), timeout=5)

            stdin_writer.write(json.dumps({"id": "fast-1", "method": "node.model_roots_get", "params": {}}) + "\n")
            stdin_writer.write(json.dumps({"cancel_id": "slow-1"}) + "\n")
            stdin_writer.flush()

            frames: list[dict[str, object]] = []
            while len(frames) < 3:
                raw = await asyncio.wait_for(asyncio.to_thread(stdout_reader.readline), timeout=5)
                assert raw
                frames.append(json.loads(raw))

            stdin_writer.close()
            await asyncio.wait_for(run_task, timeout=5)
        finally:
            if not stdin_writer.closed:
                stdin_writer.close()
            if not run_task.done():
                run_task.cancel()
                await asyncio.gather(run_task, return_exceptions=True)
            stdin_stream.close()
            stdout_stream.close()
            stdout_reader.close()

        assert {"event": "job.updated", "data": {"job_id": "job-1", "state": "running"}} in frames
        by_id = {str(f["id"]): f for f in frames if "id" in f}
        assert "result" in by_id["fast-1"]
        assert by_id["slow-1"] == {
            "id": "slow-1",
            "error": {"code": "cancelled", "message": "request cancelled"},
        }
        assert stopped_services == []

    asyncio.run(scenario())
