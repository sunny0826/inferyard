"""Unit tests for subprocess stderr extraction, service startup errors, and log-tail redaction."""

from __future__ import annotations

import asyncio
import json
import subprocess
import sys
from pathlib import Path
from unittest.mock import patch

import pytest

from inferyard.node._common import RPCError, write_atomic_json
from inferyard.node.diagnostics import ServiceStartupError, sanitize_text
from inferyard.node.engine_venv import install_managed_venv
from inferyard.node.job_orchestrator import (
    build_initial_candidate_record,
    run_candidate_job,
    validate_candidate_run_params,
)
from inferyard.node.service_supervisor import ServiceSupervisor
from tests.factories import ephemeral_port, fake_service_plan, wait_until
from tests.unit.test_node_service_supervisor import _FAKE_SERVER_CODE


def test_venv_install_captures_multiline_non_help_stderr(tmp_path: Path, monkeypatch) -> None:
    uv_stderr = (
        "Using CPython 3.12.8\n"
        "  × No solution found when resolving dependencies:\n"
        "  ╰─▶ Because vllm==99.0.0 was not found in the package registry,\n"
        "      your requirements are unsatisfiable.\n\n"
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
    assert "unsatisfiable" in venv_err.value.message and "help:" not in venv_err.value.message


def test_crashed_temp_service_sets_error_and_propagates_log_tail_to_job(tmp_path: Path) -> None:
    async def scenario():
        state_dir = tmp_path / "state"
        supervisor = ServiceSupervisor(state_dir, probe_interval=0.05)

        def fake_prepare(spec, ops_dir: Path, _results_root: Path, _reused_ep):
            ctoml = ops_dir / "candidates" / spec["bundles"][0] / "candidate.toml"
            ctoml.parent.mkdir(parents=True, exist_ok=True)
            ctoml.write_text("# candidate\n", encoding="utf-8")
            return [(spec["bundles"][0], ctoml)], 0, "llama-cpp"

        crash_argv = [sys.executable, "-c", "import sys; sys.stderr.write('CUDA error: out of memory\\n'); sys.exit(2)"]
        job_dir = state_dir / "jobs" / "job-crash-1"
        job_dir.mkdir(parents=True)
        spec = validate_candidate_run_params(
            {
                "action": "candidate_run",
                "job_id": "job-crash-1",
                "model_path": "/srv/models/m.gguf",
                "engine_path": "/srv/engines/llama-server",
                "bundles": ["quick-check"],
            }
        )
        record = build_initial_candidate_record("job-crash-1", spec, queued=False)

        async def noop_event(_name: str, _payload: dict) -> None:
            return None

        try:
            with (
                patch("inferyard.node.job_orchestrator._prepare_candidates_sync", side_effect=fake_prepare),
                patch(
                    "inferyard.node.job_orchestrator._build_temp_service_plan",
                    side_effect=lambda _c: fake_service_plan(argv=crash_argv, working_directory=tmp_path),
                ),
            ):
                await run_candidate_job(
                    state_dir=state_dir,
                    job_dir=job_dir,
                    spec=spec,
                    record=record,
                    supervisor=supervisor,
                    executor=lambda _req: (_ for _ in ()).throw(AssertionError("unused")),
                    exec_lock=asyncio.Lock(),
                    save_fn=lambda rec: write_atomic_json(job_dir / "job.json", rec),
                    event_fn=noop_event,
                )

            svc = next(iter(supervisor.services.values()))
            assert svc["crashed"] is True and svc["error"] == "engine_start_failed"
            assert record["state"] == "failed" and record["error"]["code"] == "engine_start_failed"
            assert record["error"]["details"]["exit_code"] == 2
            assert "CUDA error: out of memory" in record["error"]["details"]["log_tail"]
        finally:
            await supervisor.close()

    asyncio.run(scenario())


def test_diagnostics_redact_credentials_before_truncation_and_post_ready_crash_code(tmp_path: Path) -> None:
    raw = ("a" * 505) + " https://user:pass123@hub.local:8080 --api-key=mysecret999 Bearer sk-abcdefgh1234"
    single = sanitize_text(raw, limit=535, single_line=True)
    assert all(s not in single for s in ("pass123", "mysecret999", "sk-abcdefgh1234"))
    assert "https://***@hub.local:8080" in single

    startup_err = ServiceStartupError(
        {"error": "engine_start_failed", "exit_code": 1, "log_tail": ["loading model with --hf-token hf_secret12345678"]}
    )
    assert "hf_secret12345678" not in startup_err.log_tail and "--hf-token ***" in startup_err.log_tail

    async def scenario():
        events: list[tuple[str, str | None]] = []

        async def sink(name, data):
            events.append((name, data.get("error")))

        supervisor = ServiceSupervisor(tmp_path, event_sink=sink, probe_interval=0.05)
        port = ephemeral_port()
        await supervisor.start(
            {"service_id": "post-ready", "plan": fake_service_plan(argv=[sys.executable, "-c", _FAKE_SERVER_CODE, str(port)], port=port, working_directory=tmp_path)}
        )
        await wait_until(lambda: supervisor._record("post-ready")["status"] == "running")
        assert supervisor._record("post-ready")["status"] == "running"
        supervisor.processes["post-ready"].kill()
        await wait_until(lambda: supervisor._record("post-ready")["status"] == "exited")
        rec = supervisor._record("post-ready")
        assert rec["status"] == "exited" and rec["error"] == "engine_exited"
        assert ("service.exited", "engine_exited") in events
        await supervisor.close()

    asyncio.run(scenario())


def test_supervisor_exit_sanitizes_and_bounds_persisted_and_emitted_log_tail(tmp_path: Path) -> None:
    crash_script = (
        "import sys\n"
        "for idx in range(1, 13): sys.stderr.write(f'boot line {idx}\\n')\n"
        "sys.stderr.write('proxy=https://admin:topsecret123@proxy.corp:8080\\n')\n"
        "sys.stderr.write('\\x1b[31mauth Header Bearer sk-secretkey123456\\x1b[0m\\n')\n"
        "sys.stderr.write('fatal exit\\n'); sys.stderr.flush(); sys.exit(2)\n"
    )

    async def scenario():
        exited_payloads: list[dict] = []

        async def sink(name, data):
            if name == "service.exited":
                exited_payloads.append(data)

        supervisor = ServiceSupervisor(tmp_path, event_sink=sink, probe_interval=0.05)
        port = ephemeral_port()
        await supervisor.start(
            {"service_id": "secret-crash", "plan": fake_service_plan(argv=[sys.executable, "-c", crash_script], port=port, working_directory=tmp_path)}
        )
        await wait_until(lambda: supervisor._record("secret-crash")["status"] == "exited" and bool(exited_payloads))
        receipt = json.loads((tmp_path / "services" / "secret-crash" / "receipt.json").read_text(encoding="utf-8"))
        assert exited_payloads, "expected service.exited event"
        for tail in (receipt["log_tail"], exited_payloads[-1]["log_tail"]):
            assert isinstance(tail, list) and len(tail) == 8
            joined = "\n".join(tail)
            assert all(s not in joined for s in ("topsecret123", "sk-secretkey123456", "\x1b"))
            assert "https://***@proxy.corp:8080" in joined and "Bearer ***" in joined
        await supervisor.close()

    asyncio.run(scenario())
