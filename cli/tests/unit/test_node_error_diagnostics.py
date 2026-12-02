"""Unit tests for node download cleanup preservation, subprocess stderr, and service/agent diagnostics."""

from __future__ import annotations

import asyncio
import json
import subprocess
import sys
from pathlib import Path
from unittest.mock import patch

import pytest

from inferyard.node import cli_upgrade, download_manager
from inferyard.node.agent import NodeAgent
from inferyard.node.engine_venv import install_managed_venv
from inferyard.node.job_runner import JobRunner
from inferyard.node.rpc import RPCError
from inferyard.node.service_supervisor import ServiceSupervisor


def test_download_cleanup_oserror_preserves_primary_error(tmp_path: Path, monkeypatch) -> None:
    model_req = {
        "kind": "model",
        "title": "Tiny",
        "format": "gguf",
        "source": "huggingface",
        "source_url": f"https://huggingface.co/org/repo/resolve/{'a' * 40}/tiny.gguf",
    }

    async def scenario():
        mgr = download_manager.NodeDownloadManager(tmp_path / "state", tmp_path / "ws")

        async def failing_worker(download, _params):
            download.destination.mkdir(parents=True, exist_ok=True)
            return {"error": {"code": "checksum_mismatch", "message": "checksum_mismatch"}}

        def fail_rmtree(_path):
            raise PermissionError("locked")

        monkeypatch.setattr(mgr, "_run_worker", failing_worker)
        monkeypatch.setattr(download_manager.shutil, "rmtree", fail_rmtree)
        started = mgr.start(model_req)
        dl = mgr.downloads[started["task_id"]]
        assert dl.runner is not None
        await dl.runner
        assert dl.record["state"] == "failed"
        assert dl.record["error"] == {
            "code": "checksum_mismatch",
            "message": "checksum_mismatch",
            "cleanup_warning": "PermissionError",
        }
        await mgr.close()

    asyncio.run(scenario())


def test_venv_and_cli_upgrade_capture_multiline_non_help_stderr(
    tmp_path: Path, monkeypatch
) -> None:
    uv_stderr = (
        "Using CPython 3.12.8\n"
        "  × No solution found when resolving dependencies:\n"
        "  ╰─▶ Because vllm==99.0.0 was not found in the package registry,\n"
        "      your requirements are unsatisfiable.\n"
        "\n"
        "  help: If you want to add the package regardless of the failed resolution,\n"
        "        provide the `--frozen` flag.\n"
    )

    def fake_venv_run(cmd, **kwargs):
        assert kwargs["stderr"] == subprocess.PIPE
        raise subprocess.CalledProcessError(1, cmd, stderr=uv_stderr)

    monkeypatch.setattr("inferyard.node.engine_venv.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.node.engine_venv.subprocess.run", fake_venv_run)
    with pytest.raises(RPCError) as venv_err:
        install_managed_venv(
            tmp_path / "vllm-dest",
            {"family": "vllm", "packages": ["vllm==99.0.0"], "install_mode": "managed_venv"},
            progress_stream=False,
        )
    assert venv_err.value.code == "engine_install_failed"
    assert "No solution found when resolving dependencies:" in venv_err.value.message
    assert "unsatisfiable" in venv_err.value.message
    assert "help:" not in venv_err.value.message

    monkeypatch.setattr(sys, "prefix", str(tmp_path / "inferyard"))

    def fake_upgrade_run(cmd, **_kwargs):
        if cmd[1:3] == ["tool", "dir"]:
            return subprocess.CompletedProcess(cmd, 0, f"{tmp_path}\n", "")
        raise subprocess.CalledProcessError(1, cmd, stderr=uv_stderr)

    with pytest.raises(RPCError) as upg_err:
        cli_upgrade.upgrade_cli(
            {"version": "99.0.0"}, runner=fake_upgrade_run, uv_finder=lambda: "/usr/bin/uv"
        )
    assert upg_err.value.code == "cli_upgrade_failed"
    assert "No solution found when resolving dependencies:" in upg_err.value.message
    assert "help:" not in upg_err.value.message


def test_crashed_temp_service_sets_error_and_propagates_log_tail_to_job(tmp_path: Path) -> None:
    async def scenario():
        supervisor = ServiceSupervisor(tmp_path / "state", probe_interval=0.05)

        def fake_prepare(spec, ops_dir: Path, _results_root: Path, _reused_ep):
            cdir = ops_dir / "candidates" / spec["bundles"][0]
            cdir.mkdir(parents=True, exist_ok=True)
            ctoml = cdir / "candidate.toml"
            ctoml.write_text("# candidate\n", encoding="utf-8")
            return [(spec["bundles"][0], ctoml)], 0, "llama-cpp"

        def fake_plan(_ctoml: Path) -> dict:
            return {
                "argv": [
                    sys.executable,
                    "-c",
                    "import sys; sys.stderr.write('CUDA error: out of memory\\n'); sys.exit(2)",
                ],
                "working_directory": str(tmp_path),
                "environment": {},
                "family": "llama-cpp",
                "adapter": "local_openai_v1",
                "model_path": "/srv/models/m.gguf",
                "context_size": 8192,
            }

        runner = JobRunner(tmp_path / "state", supervisor)
        try:
            with (
                patch(
                    "inferyard.node.job_orchestrator._prepare_candidates_sync",
                    side_effect=fake_prepare,
                ),
                patch(
                    "inferyard.node.job_orchestrator._build_temp_service_plan",
                    side_effect=fake_plan,
                ),
            ):
                await runner.start_request(
                    {
                        "action": "candidate_run",
                        "job_id": "job-crash-1",
                        "model_path": "/srv/models/m.gguf",
                        "engine_path": "/srv/engines/llama-server",
                        "bundles": ["quick-check"],
                    }
                )
                await runner.tasks["job-crash-1"]

            svc = next(iter(supervisor.services.values()))
            assert svc["crashed"] is True
            assert svc["error"] == "engine_start_failed"

            job = runner.progress("job-crash-1")
            assert job["state"] == "failed"
            assert job["error"]["code"] == "engine_start_failed"
            assert job["error"]["details"]["exit_code"] == 2
            assert "CUDA error: out of memory" in job["error"]["details"]["log_tail"]
        finally:
            await runner.close()
            await supervisor.close()

    asyncio.run(scenario())


def test_agent_reconnect_logs_deduplicated_sanitized_warnings(
    tmp_path: Path, monkeypatch, capsys
) -> None:
    monkeypatch.setattr("inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["127.0.0.1:9"]})

    async def scenario():
        agent = NodeAgent(tmp_path)
        outcomes = iter(
            [
                ConnectionRefusedError("refused\x07"),
                ConnectionRefusedError("refused\x07"),
                OSError("tls handshake failed"),
            ]
        )

        async def fake_run_once(_hub: str) -> None:
            exc = next(outcomes, None)
            if exc is None:
                agent.stopping = True
                agent.wake.set()
                return
            agent.wake.set()
            raise exc

        async def fast_wait_for(coro, _timeout):
            agent.wake.clear()
            coro.close()

        agent.run_once = fake_run_once
        monkeypatch.setattr(asyncio, "wait_for", fast_wait_for)
        try:
            await agent.run()
        finally:
            await agent.close()

    asyncio.run(scenario())
    err_lines = [line for line in capsys.readouterr().err.splitlines() if line.strip()]
    assert len(err_lines) == 2
    assert "ConnectionRefusedError: refused" in err_lines[0]
    assert "\x07" not in err_lines[0]
    assert "OSError: tls handshake failed" in err_lines[1]


def test_diagnostics_redact_credentials_before_truncation_and_post_ready_crash_code(
    tmp_path: Path,
) -> None:
    from inferyard.node.diagnostics import ServiceStartupError, format_connect_failure, sanitize_text
    from tests.unit.test_node_service_supervisor import _FAKE_SERVER_CODE, _ephemeral_port

    raw = (
        ("a" * 505)
        + " https://user:pass123@hub.local:8080 --api-key=mysecret999 Bearer sk-abcdefgh1234"
    )
    single = sanitize_text(raw, limit=535, single_line=True)
    assert "pass123" not in single and "mysecret999" not in single and "sk-abcdefgh1234" not in single
    assert "https://***@hub.local:8080" in single

    startup_err = ServiceStartupError(
        {
            "error": "engine_start_failed",
            "exit_code": 1,
            "log_tail": ["loading model with --hf-token hf_secret12345678"],
        }
    )
    assert "hf_secret12345678" not in startup_err.log_tail
    assert "--hf-token ***" in startup_err.log_tail
    conn_msg = format_connect_failure(OSError("proxy https://u:pw@127.0.0.1:8888 refused"))
    assert "u:pw" not in conn_msg and "https://***@127.0.0.1:8888" in conn_msg

    async def scenario():
        events: list[tuple[str, str | None]] = []

        async def sink(name, data):
            events.append((name, data.get("error")))

        supervisor = ServiceSupervisor(tmp_path, event_sink=sink, probe_interval=0.05)
        port = _ephemeral_port()
        await supervisor.start(
            {
                "service_id": "post-ready",
                "plan": {
                    "argv": [sys.executable, "-c", _FAKE_SERVER_CODE, str(port)],
                    "environment": {},
                    "working_directory": str(tmp_path),
                    "endpoint": f"http://127.0.0.1:{port}",
                },
            }
        )
        for _ in range(100):
            if supervisor._record("post-ready")["status"] == "running":
                break
            await asyncio.sleep(0.05)
        assert supervisor._record("post-ready")["status"] == "running"
        supervisor.processes["post-ready"].kill()
        for _ in range(100):
            if supervisor._record("post-ready")["status"] == "exited":
                break
            await asyncio.sleep(0.05)
        rec = supervisor._record("post-ready")
        assert rec["status"] == "exited"
        assert rec["error"] == "engine_exited"
        assert ("service.exited", "engine_exited") in events
        await supervisor.close()

    asyncio.run(scenario())


def test_supervisor_exit_sanitizes_and_bounds_persisted_and_emitted_log_tail(
    tmp_path: Path,
) -> None:
    from tests.unit.test_node_service_supervisor import _ephemeral_port

    crash_script = "\n".join(
        [
            "import sys",
            "for idx in range(1, 13):",
            "    sys.stderr.write(f'boot line {idx}\\n')",
            "sys.stderr.write('proxy=https://admin:topsecret123@proxy.corp:8080\\n')",
            "sys.stderr.write('\\x1b[31mauth Header Bearer sk-secretkey123456\\x1b[0m\\n')",
            "sys.stderr.write('fatal exit\\n')",
            "sys.stderr.flush()",
            "sys.exit(2)",
        ]
    )

    async def scenario():
        exited_payloads: list[dict] = []

        async def sink(name, data):
            if name == "service.exited":
                exited_payloads.append(data)

        supervisor = ServiceSupervisor(tmp_path, event_sink=sink, probe_interval=0.05)
        port = _ephemeral_port()
        await supervisor.start(
            {
                "service_id": "secret-crash",
                "plan": {
                    "argv": [sys.executable, "-c", crash_script],
                    "environment": {},
                    "working_directory": str(tmp_path),
                    "endpoint": f"http://127.0.0.1:{port}",
                },
            }
        )
        for _ in range(100):
            if supervisor._record("secret-crash")["status"] == "exited" and exited_payloads:
                break
            await asyncio.sleep(0.05)

        receipt = json.loads(
            (tmp_path / "services" / "secret-crash" / "receipt.json").read_text(encoding="utf-8")
        )
        assert exited_payloads, "expected service.exited event"
        for tail in (receipt["log_tail"], exited_payloads[-1]["log_tail"]):
            assert isinstance(tail, list)
            assert len(tail) == 8
            joined = "\n".join(tail)
            assert "topsecret123" not in joined
            assert "sk-secretkey123456" not in joined
            assert "\x1b" not in joined
            assert "https://***@proxy.corp:8080" in joined
            assert "Bearer ***" in joined
        await supervisor.close()

    asyncio.run(scenario())
