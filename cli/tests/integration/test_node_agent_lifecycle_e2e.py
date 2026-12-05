"""Real loopback mTLS lifecycle tests for NodeAgent reconnect, busy upgrade guard, and autostart.

Invariants covered:
- INV-NODE-04: Active jobs block node.cli_upgrade over mTLS; control channel drops recover via
  automatic reconnect; autostart manifests render cleanly without touching host login items.
"""

from __future__ import annotations

import asyncio
import json
import plistlib
from pathlib import Path

from inferyard.contracts.node_protocol import (
    HANDSHAKE_CONTROL_LINE,
    decode_ndjson_frame,
)
from inferyard.node.agent import NodeAgent
from inferyard.node.autostart import fallback_script, launch_agent, systemd_unit, windows_run_command
from tests.integration.test_node_agent import authenticated_server_context, make_state
from tests.integration.test_node_pairing import certificates


def test_node_cli_upgrade_refuses_while_job_active_over_mtls(tmp_path: Path, monkeypatch) -> None:
    """INV-NODE-04: Active benchmark job must block node.cli_upgrade over real mTLS RPC."""
    monkeypatch.setattr(
        "inferyard.node.join.device_snapshot",
        lambda: {"cpu_model": "test-cpu", "logical_cpus": 4},
    )

    async def scenario() -> None:
        paths = certificates(tmp_path)
        rpc_reply = asyncio.get_running_loop().create_future()

        async def handler(reader, writer):
            assert await reader.readline() == HANDSHAKE_CONTROL_LINE.encode()
            _hello = decode_ndjson_frame(await reader.readline())
            writer.write(
                (
                    json.dumps(
                        {
                            "id": "upg-1",
                            "method": "node.cli_upgrade",
                            "params": {"version": "9.9.9"},
                        }
                    )
                    + "\n"
                ).encode("utf-8")
            )
            await writer.drain()
            reply = decode_ndjson_frame(await reader.readline())
            rpc_reply.set_result(reply)
            writer.close()
            await writer.wait_closed()

        server = await asyncio.start_server(
            handler, "127.0.0.1", 0, ssl=authenticated_server_context(paths)
        )
        port = server.sockets[0].getsockname()[1]
        agent = NodeAgent(make_state(tmp_path, paths, port))
        # Seed a running job record so the agent treats the node as busy.
        agent.jobs.jobs["job-busy-1"] = {"job_id": "job-busy-1", "state": "running"}
        task = asyncio.create_task(agent.run_once(f"127.0.0.1:{port}"))
        reply = await asyncio.wait_for(rpc_reply, 10)
        await asyncio.wait_for(task, 10)
        assert reply["id"] == "upg-1"
        assert reply["ok"] is False
        assert reply["error"]["code"] == "run_active", reply
        await agent.close()
        server.close()
        await server.wait_closed()

    asyncio.run(scenario())


def test_node_agent_reconnects_after_control_drop_and_flushes_rpc(
    tmp_path: Path, monkeypatch
) -> None:
    """INV-NODE-04: Dropping control TLS socket triggers reconnect and restores RPC handling."""
    monkeypatch.setattr(
        "inferyard.node.join.device_snapshot",
        lambda: {"cpu_model": "test-cpu", "logical_cpus": 4},
    )

    async def scenario() -> None:
        paths = certificates(tmp_path)
        connections = 0
        reconnected_rpc = asyncio.get_running_loop().create_future()

        async def handler(reader, writer):
            nonlocal connections
            connections += 1
            assert await reader.readline() == HANDSHAKE_CONTROL_LINE.encode()
            _hello = decode_ndjson_frame(await reader.readline())
            if connections == 1:
                # Abruptly drop first control session to simulate network interruption.
                writer.close()
                await writer.wait_closed()
                return
            writer.write(b'{"id":"rpc-after-drop","method":"service.list","params":{}}\n')
            await writer.drain()
            reply = decode_ndjson_frame(await reader.readline())
            if not reconnected_rpc.done():
                reconnected_rpc.set_result(reply)
            writer.close()
            await writer.wait_closed()

        server = await asyncio.start_server(
            handler, "127.0.0.1", 0, ssl=authenticated_server_context(paths)
        )
        port = server.sockets[0].getsockname()[1]
        agent = NodeAgent(make_state(tmp_path, paths, port))
        run_task = asyncio.create_task(agent.run())
        try:
            reply = await asyncio.wait_for(reconnected_rpc, 15)
            assert connections >= 2
            assert reply == {"id": "rpc-after-drop", "ok": True, "result": {"services": []}}
        finally:
            agent.stopping = True
            agent.wake.set()
            await asyncio.wait_for(run_task, 10)
            await agent.close()
            server.close()
            await server.wait_closed()

    asyncio.run(scenario())


def test_autostart_manifests_render_all_platforms_without_host_side_effects(tmp_path: Path) -> None:
    """INV-NODE-04: macOS, Linux, and Windows autostart manifests target isolated state_dir."""
    state_dir = tmp_path / "isolated-node"
    state_dir.mkdir()

    plist = launch_agent(state_dir)
    assert plist["Label"] == "io.inferyard.agent"
    assert str(state_dir) in plist["ProgramArguments"]
    encoded = plistlib.dumps(plist)
    assert plistlib.loads(encoded)["Label"] == "io.inferyard.agent"

    unit = systemd_unit(state_dir)
    assert "ExecStart=" in unit and str(state_dir) in unit

    script = fallback_script(state_dir)
    assert script.startswith("#!/bin/sh\n") and str(state_dir) in script

    reg_cmd = windows_run_command(state_dir, registry_key=r"HKCU\Software\InferYardTest")
    assert reg_cmd[:3] == ["reg", "add", r"HKCU\Software\InferYardTest"]
    assert any(str(state_dir) in part for part in reg_cmd)
