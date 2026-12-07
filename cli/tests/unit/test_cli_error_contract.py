"""Unit tests for CLI structured error details, trial cleanup preservation, and version queries."""

from __future__ import annotations

import asyncio
import json
import subprocess
from pathlib import Path
from unittest.mock import patch

import jsonschema
import pytest

from inferyard import cli
from inferyard.application import engine_check as engine_check_app
from inferyard.application.preparation import execute_serve
from inferyard.application.types import CommandRequest
from inferyard.contracts.redaction import redact_argv_secrets, redact_sensitive_text
from inferyard.contracts.schemas import export_schema
from inferyard.errors import ContractError, EvidenceError, PreflightError
from inferyard.provisioning import runtime_verification
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.runtime.trial_finalization import finish_trial
from tests.factories import venv_python, write_executable, write_gguf, write_installation, write_json


def test_entrypoint_populates_structured_details_for_argument_and_contract_errors(capsys) -> None:
    for argv, want_err, want_details in (
        (["--unknown-flag"], "invalid CLI arguments; use --help\n", {"reason": "unrecognized arguments: --unknown-flag"}),
        ([], "a command is required; use --help\n", {"reason": "a command is required; use --help"}),
    ):
        assert cli.main(argv) == 2
        cap = capsys.readouterr()
        assert cap.err == want_err
        payload = json.loads(cap.out)
        assert payload["limitations"] == ["invalid_input"] and payload["details"] == want_details

    assert cli.main(["init", "--out", "/tmp/unused"], handlers={"init": lambda _r: (_ for _ in ()).throw(ContractError("endpoint.url", "must use loopback host"))}) == 2
    cap = capsys.readouterr()
    assert cap.err == "endpoint.url: must use loopback host\n"
    assert json.loads(cap.out)["details"] == {"field": "endpoint.url", "reason": "must use loopback host"}

    for secret_argv, expected_reason in (
        (["--api-token=secret123"], "unrecognized arguments: --api-token=***"),
        (["init", "--out", "/tmp/unused", "--token", "secret123"], "unrecognized arguments: --token ***"),
    ):
        assert cli.main(secret_argv) == 2
        cap = capsys.readouterr()
        assert json.loads(cap.out)["details"] == {"reason": expected_reason}
        assert "secret123" not in cap.err and "secret123" not in cap.out

    assert cli.main(["--token", "secret123"]) == 2
    cap = capsys.readouterr()
    assert "secret123" not in cap.err and "secret123" not in cap.out and "'***'" in json.loads(cap.out)["details"]["reason"]

    def raise_secret_contract(_req):
        raise ContractError("endpoint.url", "rejected https://alice:hunter2@127.0.0.1:8080 with Bearer sk-secret12345678")

    assert cli.main(["init", "--out", "/tmp/unused"], handlers={"init": raise_secret_contract}) == 2
    cap = capsys.readouterr()
    assert "hunter2" not in cap.err and "sk-secret12345678" not in cap.err
    assert json.loads(cap.out)["details"] == {"field": "endpoint.url", "reason": "rejected https://***@127.0.0.1:8080 with Bearer ***"}
    assert redact_sensitive_text("invalid choice: '--token=secret123' hf_abcdef123456 ghp_1234567890ab Basic dXNlcjpwYXNz") == "invalid choice: '--token=***' *** *** Basic ***"
    assert redact_sensitive_text("--top-k 40 --some-flag-k foo -k plainsecret99") == "--top-k 40 --some-flag-k foo -k ***"


@pytest.mark.parametrize(
    ("extra_argv", "want_reason", "leaked"),
    [
        (["--password", "alpha bravo"], "unrecognized arguments: --password ***", ("alpha", "bravo")),
        (["-k", "plainsecretvalue99"], "unrecognized arguments: -k ***", ("plainsecretvalue99",)),
        (["-kExampleValue42==", "-k=ExplicitEq88==", "--top-k", "40"], "unrecognized arguments: -k*** -k=*** --top-k 40", ("ExampleValue42", "ExplicitEq88")),
    ],
)
def test_entrypoint_redacts_multiword_passwords_and_short_k_flag(
    tmp_path: Path, capsys, extra_argv: list[str], want_reason: str, leaked: tuple[str, ...]
) -> None:
    assert cli.main(["init", "--out", str(tmp_path / "x"), *extra_argv]) == 2
    cap = capsys.readouterr()
    assert json.loads(cap.out)["details"] == {"reason": want_reason}
    for secret in leaked:
        assert secret not in cap.out and secret not in cap.err
    assert redact_argv_secrets("unrecognized arguments: -hftTokenPad99==", ["-hftTokenPad99=="]) == "unrecognized arguments: -hft***"


@pytest.mark.parametrize(
    ("exc", "want_code", "want_lim"),
    [
        (PreflightError("local_engine_discovery_failed: connection reset"), 2, ["local_engine_discovery_failed"]),
        (EvidenceError("conflicting_verify_artifacts:export,public"), 4, ["conflicting_verify_artifacts"]),
    ],
)
def test_entrypoint_preserves_colon_prefixed_safe_reasons(capsys, exc, want_code, want_lim) -> None:
    assert cli.main(["init", "--out", "/tmp/unused"], handlers={"init": lambda _r: (_ for _ in ()).throw(exc)}) == want_code
    assert json.loads(capsys.readouterr().out)["limitations"] == want_lim


def test_serve_prepare_forwards_context_limit_details(tmp_path: Path) -> None:
    gguf = write_gguf(tmp_path / "tiny.gguf", arch="llama", context_length=4096, payload=b"0" * 512)
    no_limit_gguf = write_gguf(tmp_path / "nolimit.gguf", arch="llama", payload=b"0" * 512)
    exe = write_executable(tmp_path / "llama-server")
    dir_model = tmp_path / "dir-model"
    write_json(dir_model / "config.json", {"max_position_embeddings": 8192})
    venv_py = write_executable(venv_python(tmp_path))
    inst = write_installation(tmp_path / "installation.json", "vllm", venv_py, working_directory=tmp_path, runtime_roots=[tmp_path / "venv"])

    cases = [
        (CommandRequest("serve prepare", model_path=gguf, engine_path=exe, context_size=16384, out=tmp_path / "out-gguf"), {"requested_context_size": 16384, "max_context_size": 4096}),
        (CommandRequest("serve prepare", model_path=no_limit_gguf, engine_path=exe, context_size=8192, out=tmp_path / "out-nolimit"), None),
        (CommandRequest("serve prepare", model_path=dir_model, installation=inst, context_size=32768, out=tmp_path / "out-dir"), {"requested_context_size": 32768, "max_context_size": 8192}),
    ]
    for req, want_details in cases:
        code, res = execute_serve(req)
        assert code == 2 and res.limitations == ("model_context_unsupported",) and res.details == want_details


def test_finish_trial_preserves_primary_error_and_ignores_stopped_sampler_cancel() -> None:
    class _BrokenStore:
        sealed, run_id = False, "run-1"
        has_observation = staticmethod(lambda *_a, **_k: True)

        def observe(self, *_a, **_k):
            raise EvidenceError("evidence_append_failed")

        event = observe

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
        exited = False

        def __exit__(self, *_a):
            self.exited = True

    async def _finish(store, adapter, task, code, reason, *, lock, locked, single):
        return await finish_trial(
            store, adapter, _Sampler(), task, {}, lambda: {}, code, reason,
            lock=lock, locked=locked, safety=None, started_at=0.0, allowed_seconds=10.0, single=single,
        )

    async def run_cases():
        async def failing_sampler():
            raise RuntimeError("sampler boom")

        for primary in ((2, "warmup_failed"), (3, "memory_safety_budget_reached"), (130, "user_cancelled")):
            for single in (True, False):
                lock = _Lock()
                task = asyncio.create_task(failing_sampler())
                await asyncio.sleep(0)
                assert await _finish(_BrokenStore(), _BrokenAdapter(), task, *primary, lock=lock, locked=True, single=single) == primary
                assert lock.exited is True

        clean_closed = {"closed": False}

        class _CleanStore:
            sealed, run_id = True, "run-clean"
            has_observation = staticmethod(lambda *_a, **_k: True)
            observe = staticmethod(lambda *_a, **_k: None)

            def close(self):
                clean_closed["closed"] = True

        async def sleeping_sampler():
            await asyncio.sleep(60)

        s_task = asyncio.create_task(sleeping_sampler())
        await asyncio.sleep(0)
        s_task.cancel()
        with patch("inferyard.runtime.trial_finalization.seal_trial"):
            assert await _finish(_CleanStore(), None, s_task, 0, "plan_finished", lock=_Lock(), locked=False, single=False) == (0, "plan_finished")
        assert clean_closed["closed"] is True

        b_task = asyncio.create_task(failing_sampler())
        await asyncio.sleep(0)
        with patch("inferyard.runtime.trial_finalization.seal_trial"):
            assert await _finish(_CleanStore(), None, b_task, 0, "plan_finished", lock=_Lock(), locked=False, single=False) == (4, "sampler_failed")

    asyncio.run(run_cases())


def test_query_version_attaches_sanitized_exit_code_and_stderr_tail(tmp_path: Path, monkeypatch) -> None:
    engine = tmp_path / "llama-server"
    engine.write_text("#!/bin/sh\n", encoding="utf-8")
    noisy = "prefix-" + ("x" * 600) + "\x1b[31m\x07--hf-token=hf_topsecret99999 missing libcuda.so.1\x1b[0m\n"
    monkeypatch.setattr(runtime_verification.subprocess, "run", lambda *_a, **_k: subprocess.CompletedProcess(["llama-server", "--version"], 127, "", noisy))

    with pytest.raises(PreparationError) as err_exit:
        runtime_verification.query_version(engine, r"version")
    assert (err_exit.value.reason, err_exit.value.code) == ("engine_version_query_failed", 4)
    assert err_exit.value.details is not None and err_exit.value.details["exit_code"] == 127
    stderr_tail = err_exit.value.details["stderr_tail"]
    assert len(stderr_tail) <= 512 and stderr_tail.endswith("--hf-token=*** missing libcuda.so.1")
    assert all(s not in stderr_tail for s in ("hf_topsecret99999", "\x07", "\x1b"))

    monkeypatch.setattr(engine_check_app, "_verify", lambda _r: (_ for _ in ()).throw(err_exit.value))
    chk_code, chk_res = engine_check_app.execute(CommandRequest("engine check", engine_path=engine))
    assert (chk_code, chk_res.status, chk_res.limitations, chk_res.details) == (4, "error", ("engine_version_query_failed",), err_exit.value.details)
    wire = {
        "command": chk_res.command, "status": chk_res.status, "completeness": chk_res.completeness,
        "run_id": chk_res.run_id, "evidence_dir": chk_res.evidence_dir,
        "limitations": list(chk_res.limitations), "details": chk_res.details,
    }
    jsonschema.validate(wire, export_schema("engine_check"))

    monkeypatch.setattr(
        runtime_verification.subprocess, "run",
        lambda *_a, **_k: (_ for _ in ()).throw(subprocess.TimeoutExpired(["llama-server", "--version"], 30, stderr=b"hung in init\x00")),
    )
    with pytest.raises(PreparationError) as err_timeout:
        runtime_verification.query_version(engine, r"version")
    assert err_timeout.value.details == {"exit_code": None, "timed_out": True, "stderr_tail": "hung in init"}


def test_entrypoint_internal_error_emits_tool_internal_error_and_redacted_detail(capsys) -> None:
    def raise_import(_req):
        raise ImportError("cannot import helper while using Bearer sk-secret12345678\nand https://u:pw@host/x")

    assert cli.main(["init", "--out", "/tmp/unused"], handlers={"init": raise_import}) == 4
    cap = capsys.readouterr()
    payload = json.loads(cap.out)
    assert payload["limitations"] == ["tool_internal_error"]
    detail = payload["details"]["detail"]
    assert detail.startswith("ImportError: cannot import helper") and "ImportError:" in cap.err
    assert "sk-secret12345678" not in detail and "pw@" not in detail and "sk-secret12345678" not in cap.err
