"""Unit tests for CLI structured error details, trial cleanup preservation, and version queries."""

from __future__ import annotations

import asyncio
import json
import os
import struct
import subprocess
from pathlib import Path
from unittest.mock import patch

import pytest

from inferyard import cli
from inferyard.application import engine_check as engine_check_app
from inferyard.application import serve as serve_app
from inferyard.application.types import CommandRequest
from inferyard.contracts.redaction import redact_sensitive_text
from inferyard.contracts.schemas import export_schema
from inferyard.errors import ContractError, EvidenceError, PreflightError
from inferyard.provisioning import runtime_verification
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.runtime.trial_finalization import finish_trial


def _write_gguf(path: Path, meta: dict[str, str | int]) -> None:
    parts = [struct.pack("<4sIQQ", b"GGUF", 3, 1, len(meta))]
    for key, val in meta.items():
        kb = key.encode("utf-8")
        if isinstance(val, str):
            vb = val.encode("utf-8")
            parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<IQ", 8, len(vb)) + vb)
        else:
            parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<II", 4, val))
    parts.append(b"0" * 512)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(b"".join(parts))


def test_entrypoint_populates_structured_details_for_argument_and_contract_errors(capsys) -> None:
    code = cli.main(["--unknown-flag"])
    captured = capsys.readouterr()
    assert code == 2
    assert captured.err == "invalid CLI arguments; use --help\n"
    payload = json.loads(captured.out)
    assert payload["limitations"] == ["invalid_input"]
    assert payload["details"] == {"reason": "unrecognized arguments: --unknown-flag"}

    code = cli.main([])
    captured = capsys.readouterr()
    assert code == 2
    assert captured.err == "a command is required; use --help\n"
    assert json.loads(captured.out)["details"] == {"reason": "a command is required; use --help"}

    def raise_contract(_req):
        raise ContractError("endpoint.url", "must use loopback host")

    code = cli.main(["init", "--out", "/tmp/unused"], handlers={"init": raise_contract})
    captured = capsys.readouterr()
    assert code == 2
    assert captured.err == "endpoint.url: must use loopback host\n"
    contract_payload = json.loads(captured.out)
    assert contract_payload["limitations"] == ["invalid_input"]
    assert contract_payload["details"] == {
        "field": "endpoint.url",
        "reason": "must use loopback host",
    }

    for secret_argv, expected_reason in (
        (["--api-token=secret123"], "unrecognized arguments: --api-token=***"),
        (["init", "--out", "/tmp/unused", "--token", "secret123"], "unrecognized arguments: --token ***"),
    ):
        code = cli.main(secret_argv)
        captured = capsys.readouterr()
        assert code == 2
        secret_payload = json.loads(captured.out)
        assert secret_payload["details"] == {"reason": expected_reason}
        assert "secret123" not in captured.err
        assert "secret123" not in captured.out

    code = cli.main(["--token", "secret123"])
    captured = capsys.readouterr()
    assert code == 2
    assert "secret123" not in captured.err
    assert "secret123" not in captured.out
    assert "'***'" in json.loads(captured.out)["details"]["reason"]

    def raise_secret_contract(_req):
        raise ContractError(
            "endpoint.url",
            "rejected https://alice:hunter2@127.0.0.1:8080 with Bearer sk-secret12345678",
        )

    code = cli.main(["init", "--out", "/tmp/unused"], handlers={"init": raise_secret_contract})
    captured = capsys.readouterr()
    assert code == 2
    assert "hunter2" not in captured.err and "sk-secret12345678" not in captured.err
    assert json.loads(captured.out)["details"] == {
        "field": "endpoint.url",
        "reason": "rejected https://***@127.0.0.1:8080 with Bearer ***",
    }
    assert (
        redact_sensitive_text(
            "invalid choice: '--token=secret123' hf_abcdef123456 ghp_1234567890ab Basic dXNlcjpwYXNz"
        )
        == "invalid choice: '--token=***' *** *** Basic ***"
    )
    assert (
        redact_sensitive_text("--top-k 40 --some-flag-k foo -k plainsecret99")
        == "--top-k 40 --some-flag-k foo -k ***"
    )


def test_entrypoint_redacts_multiword_passwords_and_short_k_flag(
    tmp_path: Path, capsys
) -> None:
    code = cli.main(["init", "--out", str(tmp_path / "x"), "--password", "alpha bravo"])
    captured = capsys.readouterr()
    assert code == 2
    payload = json.loads(captured.out)
    assert payload["details"] == {"reason": "unrecognized arguments: --password ***"}
    for leaked in ("alpha", "bravo"):
        assert leaked not in captured.out
        assert leaked not in captured.err

    code_k = cli.main(["init", "--out", str(tmp_path / "y"), "-k", "plainsecretvalue99"])
    captured_k = capsys.readouterr()
    assert code_k == 2
    payload_k = json.loads(captured_k.out)
    assert payload_k["details"] == {"reason": "unrecognized arguments: -k ***"}
    assert "plainsecretvalue99" not in captured_k.out
    assert "plainsecretvalue99" not in captured_k.err

    code_attached = cli.main(
        [
            "init",
            "--out",
            str(tmp_path / "z"),
            "-kExampleValue42==",
            "-k=ExplicitEq88==",
            "--top-k",
            "40",
        ]
    )
    captured_attached = capsys.readouterr()
    assert code_attached == 2
    payload_attached = json.loads(captured_attached.out)
    assert payload_attached["details"] == {
        "reason": "unrecognized arguments: -k*** -k=*** --top-k 40"
    }
    for secret in ("ExampleValue42", "ExplicitEq88"):
        assert secret not in captured_attached.out
        assert secret not in captured_attached.err

    from inferyard.contracts.redaction import redact_argv_secrets

    assert (
        redact_argv_secrets(
            "unrecognized arguments: -hftTokenPad99==",
            ["-hftTokenPad99=="],
        )
        == "unrecognized arguments: -hft***"
    )


def test_entrypoint_preserves_colon_prefixed_safe_reasons(capsys) -> None:
    def raise_preflight(_req):
        raise PreflightError("local_engine_discovery_failed: connection reset")

    code = cli.main(["init", "--out", "/tmp/unused"], handlers={"init": raise_preflight})
    captured = capsys.readouterr()
    assert code == 2
    assert json.loads(captured.out)["limitations"] == ["local_engine_discovery_failed"]

    def raise_evidence(_req):
        raise EvidenceError("conflicting_verify_artifacts:export,public")

    code = cli.main(["init", "--out", "/tmp/unused"], handlers={"init": raise_evidence})
    captured = capsys.readouterr()
    assert code == 4
    assert json.loads(captured.out)["limitations"] == ["conflicting_verify_artifacts"]


def test_serve_prepare_forwards_context_limit_details(tmp_path: Path) -> None:
    gguf = tmp_path / "tiny.gguf"
    _write_gguf(gguf, {"general.architecture": "llama", "llama.context_length": 4096})
    exe = tmp_path / "llama-server"
    exe.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    if os.name != "nt":
        exe.chmod(0o755)

    code, res = serve_app.execute(
        CommandRequest(
            "serve prepare",
            model_path=gguf,
            engine_path=exe,
            context_size=16384,
            out=tmp_path / "out-gguf",
        )
    )
    assert code == 2
    assert res.limitations == ("model_context_unsupported",)
    assert res.details == {"requested_context_size": 16384, "max_context_size": 4096}

    no_limit_gguf = tmp_path / "nolimit.gguf"
    _write_gguf(no_limit_gguf, {"general.architecture": "llama"})
    code2, res2 = serve_app.execute(
        CommandRequest(
            "serve prepare",
            model_path=no_limit_gguf,
            engine_path=exe,
            context_size=8192,
            out=tmp_path / "out-nolimit",
        )
    )
    assert code2 == 2
    assert res2.limitations == ("model_context_unsupported",)
    assert res2.details is None

    dir_model = tmp_path / "dir-model"
    dir_model.mkdir()
    (dir_model / "config.json").write_text(
        json.dumps({"max_position_embeddings": 8192}), encoding="utf-8"
    )
    venv_py = tmp_path / "venv" / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")
    venv_py.parent.mkdir(parents=True)
    venv_py.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    if os.name != "nt":
        venv_py.chmod(0o755)
    inst = tmp_path / "installation.json"
    inst.write_text(
        json.dumps(
            {
                "schema_version": 3,
                "definition": "local-engine-installation.v1",
                "family": "vllm",
                "executable": str(venv_py),
                "working_directory": str(tmp_path),
                "runtime_roots": [str(tmp_path / "venv")],
                "environment": {},
            }
        ),
        encoding="utf-8",
    )
    code3, res3 = serve_app.execute(
        CommandRequest(
            "serve prepare",
            model_path=dir_model,
            installation=inst,
            context_size=32768,
            out=tmp_path / "out-dir",
        )
    )
    assert code3 == 2
    assert res3.limitations == ("model_context_unsupported",)
    assert res3.details == {"requested_context_size": 32768, "max_context_size": 8192}


def test_finish_trial_preserves_primary_error_and_ignores_stopped_sampler_cancel() -> None:
    class _BrokenStore:
        sealed = False
        run_id = "run-1"

        def has_observation(self, *_a, **_k):
            return True

        def observe(self, *_a, **_k):
            raise EvidenceError("evidence_append_failed")

        def event(self, *_a, **_k):
            raise EvidenceError("evidence_append_failed")

        def close(self):
            raise EvidenceError("evidence_flush_failed")

    class _BrokenAdapter:
        async def close(self):
            raise RuntimeError("close boom")

    class _Sampler:
        stopped = False

        def set_phase(self, _phase):
            return None

    class _Lock:
        def __init__(self):
            self.exited = False

        def __exit__(self, *_a):
            self.exited = True

    async def run_cases():
        for primary in (
            (2, "warmup_failed"),
            (3, "memory_safety_budget_reached"),
            (130, "user_cancelled"),
        ):
            for single in (True, False):
                lock = _Lock()

                async def failing_sampler():
                    raise RuntimeError("sampler boom")

                task = asyncio.create_task(failing_sampler())
                await asyncio.sleep(0)
                code, reason = await finish_trial(
                    _BrokenStore(),
                    _BrokenAdapter(),
                    _Sampler(),
                    task,
                    {},
                    lambda: {},
                    primary[0],
                    primary[1],
                    lock=lock,
                    locked=True,
                    safety=None,
                    started_at=0.0,
                    allowed_seconds=10.0,
                    single=single,
                )
                assert (code, reason) == primary
                assert lock.exited is True

        clean_closed = {"closed": False}

        class _CleanStore:
            sealed = True
            run_id = "run-clean"

            def has_observation(self, *_a, **_k):
                return True

            def observe(self, *_a, **_k):
                return None

            def close(self):
                clean_closed["closed"] = True

        async def sleeping_sampler():
            await asyncio.sleep(60)

        sampler = _Sampler()
        s_task = asyncio.create_task(sleeping_sampler())
        await asyncio.sleep(0)
        s_task.cancel()
        with patch("inferyard.runtime.trial_finalization.seal_trial"):
            code, reason = await finish_trial(
                _CleanStore(),
                None,
                sampler,
                s_task,
                {},
                lambda: {},
                0,
                "plan_finished",
                lock=_Lock(),
                locked=False,
                safety=None,
                started_at=0.0,
                allowed_seconds=10.0,
                single=False,
            )
        assert (code, reason) == (0, "plan_finished")
        assert clean_closed["closed"] is True

        async def broken_sampler():
            raise RuntimeError("real sampler failure")

        b_task = asyncio.create_task(broken_sampler())
        await asyncio.sleep(0)
        with patch("inferyard.runtime.trial_finalization.seal_trial"):
            code2, reason2 = await finish_trial(
                _CleanStore(),
                None,
                _Sampler(),
                b_task,
                {},
                lambda: {},
                0,
                "plan_finished",
                lock=_Lock(),
                locked=False,
                safety=None,
                started_at=0.0,
                allowed_seconds=10.0,
                single=False,
            )
        assert (code2, reason2) == (4, "sampler_failed")

    asyncio.run(run_cases())


def test_query_version_attaches_sanitized_exit_code_and_stderr_tail(
    tmp_path: Path, monkeypatch
) -> None:
    import jsonschema

    engine = tmp_path / "llama-server"
    engine.write_text("#!/bin/sh\n", encoding="utf-8")
    noisy = (
        "prefix-"
        + ("x" * 600)
        + "\x1b[31m\x07--hf-token=hf_topsecret99999 missing libcuda.so.1\x1b[0m\n"
    )

    monkeypatch.setattr(
        runtime_verification.subprocess,
        "run",
        lambda *_a, **_k: subprocess.CompletedProcess(["llama-server", "--version"], 127, "", noisy),
    )
    with pytest.raises(PreparationError) as err_exit:
        runtime_verification.query_version(engine, r"version")
    assert err_exit.value.reason == "engine_version_query_failed"
    assert err_exit.value.code == 4
    assert err_exit.value.details is not None
    assert err_exit.value.details["exit_code"] == 127
    stderr_tail = err_exit.value.details["stderr_tail"]
    assert len(stderr_tail) <= 512
    assert stderr_tail.endswith("--hf-token=*** missing libcuda.so.1")
    assert "hf_topsecret99999" not in stderr_tail
    assert "\x07" not in stderr_tail and "\x1b" not in stderr_tail

    def fail_verify(_req):
        raise err_exit.value

    monkeypatch.setattr(engine_check_app, "_verify", fail_verify)
    chk_code, chk_res = engine_check_app.execute(
        CommandRequest("engine check", engine_path=engine)
    )
    assert chk_code == 4
    assert chk_res.status == "error"
    assert chk_res.limitations == ("engine_version_query_failed",)
    assert chk_res.details == err_exit.value.details
    wire = {
        "command": chk_res.command,
        "status": chk_res.status,
        "completeness": chk_res.completeness,
        "run_id": chk_res.run_id,
        "evidence_dir": chk_res.evidence_dir,
        "limitations": list(chk_res.limitations),
        "details": chk_res.details,
    }
    jsonschema.validate(wire, export_schema("engine_check"))

    def raise_timeout(*_a, **_k):
        raise subprocess.TimeoutExpired(["llama-server", "--version"], 30, stderr=b"hung in init\x00")

    monkeypatch.setattr(runtime_verification.subprocess, "run", raise_timeout)
    with pytest.raises(PreparationError) as err_timeout:
        runtime_verification.query_version(engine, r"version")
    assert err_timeout.value.details == {
        "exit_code": None,
        "timed_out": True,
        "stderr_tail": "hung in init",
    }


def test_entrypoint_internal_error_emits_tool_internal_error_and_redacted_detail(capsys) -> None:
    def raise_import(_req):
        raise ImportError(
            "cannot import helper while using Bearer sk-secret12345678\nand https://u:pw@host/x"
        )

    code = cli.main(["init", "--out", "/tmp/unused"], handlers={"init": raise_import})
    captured = capsys.readouterr()
    assert code == 4
    payload = json.loads(captured.out)
    assert payload["limitations"] == ["tool_internal_error"]
    detail = payload["details"]["detail"]
    assert detail.startswith("ImportError: cannot import helper")
    assert "sk-secret12345678" not in detail
    assert "pw@" not in detail
    assert "sk-secret12345678" not in captured.err
    assert "ImportError:" in captured.err
