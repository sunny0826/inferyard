"""Real-boundary integration test for `matrix run` via NodeTrialExecutor and ServiceSupervisor.

Invariants covered:
- INV-MATRIX-01: NodeTrialExecutor + ServiceSupervisor + run_candidate_job execute real
  smoke gate, smoke cache reuse, L07 decode speed extraction, speed-floor check,
  forbidden extra_args block, and idempotent resume without re-running terminal trials.
"""

from __future__ import annotations

import asyncio
import json
import os
import platform
import struct
import sys
import textwrap
from pathlib import Path

import pytest

from inferyard import __version__
from inferyard.bundles.registry import bundle_bytes
from inferyard.config.local_engines import candidate as local_candidate
from inferyard.errors import ContractError
from inferyard.matrix.plan import load_plan
from inferyard.matrix.preflight import GIB, Probes
from inferyard.matrix.runner import MatrixDeps, run_matrix
from inferyard.matrix.trial import NodeTrialExecutor
from inferyard.platforms.local_engines import startup as local_startup
from inferyard.runtime import lock as host_locking


def _fake_gguf(ctx_len: int = 8192, name: str = "Fake-Matrix-GGUF") -> bytes:
    buf = bytearray(b"GGUF")
    buf += struct.pack("<IQ", 3, 1)
    kvs = [
        ("general.name", 8, name),
        ("general.architecture", 8, "llama"),
        ("general.file_type", 4, 0),
        ("llama.context_length", 4, ctx_len),
        ("tokenizer.chat_template", 8, "{{ messages }}"),
    ]
    buf += struct.pack("<Q", len(kvs))
    for key, kind, val in kvs:
        kb = key.encode("utf-8")
        buf += struct.pack("<Q", len(kb)) + kb + struct.pack("<I", kind)
        if kind == 8:
            vb = str(val).encode("utf-8")
            buf += struct.pack("<Q", len(vb)) + vb
        else:
            buf += struct.pack("<I", int(val))
    return bytes(buf)


def _write_fake_llama_server(
    path: Path,
    *,
    answer_mode: str,
    decode_tps: float = 42.0,
    answers_file: Path | None = None,
) -> Path:
    """Create an executable fake llama-server serving OpenAI SSE + llama.cpp timings."""
    answers_literal = str(answers_file) if answers_file is not None else ""
    script = textwrap.dedent(
        f"""\
        #!{sys.executable}
        import json, sys
        from http.server import BaseHTTPRequestHandler, HTTPServer
        from pathlib import Path

        args = sys.argv[1:]
        if "--version" in args:
            print("version: 12232 (f702476)")
            sys.exit(0)

        def arg(names, default=""):
            for i, a in enumerate(args):
                if a in names and i + 1 < len(args):
                    return args[i + 1]
            return default

        host = arg(("--host",), "127.0.0.1")
        port = int(arg(("--port",), "8080"))
        model = arg(("-m", "--model"), "")
        alias = arg(("--alias",), Path(model).stem if model else "fake")
        n_ctx = int(arg(("-c", "--ctx-size"), "4096"))
        answers_path = {answers_literal!r}
        answers = json.loads(Path(answers_path).read_text(encoding="utf-8")) if answers_path else {{}}
        mode = {answer_mode!r}
        decode_tps = {decode_tps!r}

        class Handler(BaseHTTPRequestHandler):
            def _json(self, obj, code=200):
                raw = json.dumps(obj, ensure_ascii=False).encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def do_GET(self):
                if self.path == "/health":
                    self._json({{"status": "ok"}})
                elif self.path == "/metrics":
                    body = b"llamacpp:requests_processing 0\\nllamacpp:requests_deferred 0\\n"
                    self.send_response(200)
                    self.send_header("Content-Type", "text/plain")
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                elif self.path == "/v1/models":
                    self._json({{"data": [{{"id": alias, "object": "model"}}]}})
                elif self.path == "/props":
                    self._json({{
                        "build_info": "b12232-f702476",
                        "total_slots": 1,
                        "default_generation_settings": {{"n_ctx": n_ctx}},
                        "model_path": model,
                        "chat_template": "{{{{ messages }}}}",
                    }})
                elif self.path == "/slots":
                    self._json([{{"id": 0, "is_processing": False, "n_ctx": n_ctx, "params": {{}}}}])
                else:
                    self._json({{"error": "not_found"}}, 404)

            def do_POST(self):
                length = int(self.headers.get("Content-Length", "0"))
                body = json.loads(self.rfile.read(length) or b"{{}}")
                if self.path == "/apply-template":
                    msgs = "\\n".join(str(m.get("content", "")) for m in body.get("messages", []))
                    self._json({{"prompt": msgs}})
                    return
                if self.path == "/tokenize":
                    self._json({{"tokens": [1, 2, 3, 4]}})
                    return
                if self.path == "/v1/chat/completions":
                    prompt = "\\n".join(str(m.get("content", "")) for m in body.get("messages", []))
                    if mode == "pass":
                        if "svg" in prompt.lower() or "鹈鹕" in prompt:
                            out = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4"/></svg>'
                        else:
                            out = answers.get(prompt.strip(), "WRONG_ANSWER")
                    else:
                        out = "WRONG_ANSWER"
                    comp_n = 16
                    pred_ms = (comp_n / decode_tps) * 1000.0
                    payload = {{
                        "choices": [{{"index": 0, "delta": {{"content": out}}, "finish_reason": "stop"}}],
                        "usage": {{"prompt_tokens": 8, "completion_tokens": comp_n}},
                        "timings": {{
                            "cache_n": 0, "prompt_n": 8, "prompt_ms": 20.0,
                            "predicted_n": comp_n, "predicted_ms": pred_ms,
                            "predicted_per_second": decode_tps,
                        }},
                    }}
                    if body.get("stream"):
                        chunk = f"data: {{json.dumps(payload, ensure_ascii=False)}}\\n\\ndata: [DONE]\\n\\n".encode("utf-8")
                        self.send_response(200)
                        self.send_header("Content-Type", "text/event-stream")
                        self.send_header("Content-Length", str(len(chunk)))
                        self.end_headers()
                        self.wfile.write(chunk)
                    else:
                        payload["choices"][0]["message"] = {{"role": "assistant", "content": out}}
                        self._json(payload)
                    return
                self._json({{"error": "not_found"}}, 404)

            def log_message(self, *args):
                return

        HTTPServer((host, port), Handler).serve_forever()
        """
    )
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(script, encoding="utf-8")
    path.chmod(0o755)
    return path


def _probes() -> Probes:
    return Probes(
        host_dirty=lambda: False,
        available_ram=lambda: 32 * GIB,
        free_vram=lambda: None,
        process_names=lambda: set(),
        sleep=lambda _s: None,
    )


def _export_real_report(run_dirs: list[str], report_dir: Path) -> str:
    from inferyard.reporting.studio_report import write_studio_report

    write_studio_report([Path(item) for item in run_dirs], report_dir)
    return str(report_dir / "studio.json")


@pytest.mark.skipif(os.name == "nt", reason="POSIX shebang fake llama-server")
def test_matrix_real_executor_smoke_gate_decode_floor_and_resume(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """INV-MATRIX-01: Real NodeTrialExecutor + ServiceSupervisor end-to-end matrix run & resume."""
    monkeypatch.setattr(host_locking, "LOCK_PATH", tmp_path / "host.lock")
    monkeypatch.setattr(host_locking, "STATE_PATH", tmp_path / "host-state.json")
    if platform.system() == "Linux":
        import inferyard.platforms.boundary_observer as boundary_mod
        import inferyard.platforms.identity as identity_mod
        import inferyard.platforms.linux_environment as linux_env_mod

        orig_snap = linux_env_mod.environment_snapshot

        def _linux_vm_snapshot(*args, **kwargs):
            snap = orig_snap(*args, **kwargs)
            if snap.get("ac_online") is None:
                snap["ac_online"] = True
            if snap.get("profile") is None:
                snap["profile"] = "performance"
            if snap.get("governor") is None:
                snap["governor"] = "performance"
            if snap.get("epp") is None:
                snap["epp"] = "performance"
            return snap

        for mod in (linux_env_mod, identity_mod, local_candidate, boundary_mod):
            monkeypatch.setattr(mod, "environment_snapshot", _linux_vm_snapshot)

    smoke_doc = json.loads(bundle_bytes("zh-smoke").decode("utf-8"))
    answers_file = tmp_path / "smoke-answers.json"
    answers_file.write_text(
        json.dumps(
            {case["prompt"].strip(): case["reference_answer"] for case in smoke_doc["cases"]},
            ensure_ascii=False,
        ),
        encoding="utf-8",
    )

    model = tmp_path / "models" / "fake.gguf"
    model.parent.mkdir(parents=True)
    model.write_bytes(_fake_gguf())

    good_engine = _write_fake_llama_server(
        tmp_path / "engines" / "good" / "llama-server",
        answer_mode="pass",
        decode_tps=48.0,
        answers_file=answers_file,
    )
    bad_engine = _write_fake_llama_server(
        tmp_path / "engines" / "bad" / "llama-server",
        answer_mode="fail",
        decode_tps=48.0,
    )

    # Shebang Python scripts report sys.executable as psutil exe(); allow only our two fake
    # fixtures while keeping every other startup/argv/model/context validation check intact.
    fake_paths = {good_engine.resolve(), bad_engine.resolve()}
    py_exe = Path(sys.executable).resolve()
    orig_exec_matches = local_startup._executable_matches

    def _match_with_shebang_fixture(family: str, actual: Path, declared: Path) -> bool:
        if declared.resolve() in fake_paths and actual == py_exe:
            return True
        return orig_exec_matches(family, actual, declared)

    monkeypatch.setattr(local_startup, "_executable_matches", _match_with_shebang_fixture)
    monkeypatch.setattr(local_candidate, "_executable_matches", _match_with_shebang_fixture)

    # Reject forbidden credential extra_args before touching any engine.
    bad_plan_path = tmp_path / "bad-plan.json"
    bad_plan_path.write_text(
        json.dumps(
            {
                "schema_version": 3,
                "run_id": "mx-bad-args",
                "node": "ci-node",
                "suite": "zh-svg-pelican",
                "reasoning_mode": "off",
                "groups": [
                    {
                        "id": "g1",
                        "engines": [{"name": "Good", "path": str(good_engine), "family": "llama-cpp"}],
                        "models": [{"name": "M", "path": str(model)}],
                        "context_sizes": [4096],
                        "variants": [{"label": "evil", "args": ["--api-key", "secret"]}],
                    }
                ],
            }
        ),
        encoding="utf-8",
    )
    with pytest.raises(ContractError):
        load_plan(bad_plan_path)

    # Real plan: smoke gate + speed-floor pass + cached smoke & speed-floor fail + smoke_blocked.
    plan_path = tmp_path / "plan.json"
    plan_path.write_text(
        json.dumps(
            {
                "schema_version": 3,
                "run_id": "mx-real-e2e",
                "node": "ci-node",
                "expected_version": __version__,
                "suite": "zh-svg-pelican",
                "reasoning_mode": "off",
                "smoke": {"suite": "zh-smoke", "min_pass_rate": 0.5},
                "groups": [
                    {
                        "id": "pass-group",
                        "engines": [{"name": "Good", "path": str(good_engine), "family": "llama-cpp"}],
                        "models": [{"name": "M", "path": str(model)}],
                        "context_sizes": [4096],
                        "variants": [{"label": "base", "args": ["-fa", "on"]}],
                        "min_speed_tps": 30,
                    },
                    {
                        "id": "slow-group",
                        "engines": [{"name": "Good", "path": str(good_engine), "family": "llama-cpp"}],
                        "models": [{"name": "M", "path": str(model)}],
                        "context_sizes": [4096],
                        "variants": [{"label": "strict", "args": []}],
                        "min_speed_tps": 60,
                    },
                    {
                        "id": "blocked-group",
                        "engines": [{"name": "Bad", "path": str(bad_engine), "family": "llama-cpp"}],
                        "models": [{"name": "M", "path": str(model)}],
                        "context_sizes": [4096],
                        "variants": [{"label": "base", "args": []}],
                        "min_speed_tps": 30,
                    },
                ],
            }
        ),
        encoding="utf-8",
    )

    out_dir = tmp_path / "matrix-out"

    async def execute_once() -> tuple[int, dict]:
        executor = NodeTrialExecutor(tmp_path / "state")
        await executor.open()
        try:
            deps = MatrixDeps(executor, _export_real_report, _probes(), settle_seconds=0)
            return await run_matrix(plan_path, out_dir, deps)
        finally:
            await executor.close()

    code, summary = asyncio.run(execute_once())
    assert code == 3 and summary["status"] == "partial", summary
    assert len(summary["smoke"]) == 2
    smoke_by_engine = {entry["engine"]: entry for entry in summary["smoke"]}
    assert smoke_by_engine["Good"]["status"] == "passed"
    assert smoke_by_engine["Good"]["passed"] == 40 and smoke_by_engine["Good"]["total"] == 40
    assert smoke_by_engine["Bad"]["status"] == "failed"
    assert smoke_by_engine["Bad"]["reason"] == "smoke_below_threshold"

    # Verify cross-group smoke cache reuse: slow-group shares Good x M with pass-group,
    # so only pass-group and blocked-group may have smoke attempt directories (1 attempt each).
    smoke_dirs = sorted(p.name for p in (out_dir / "smoke").iterdir() if p.is_dir())
    assert smoke_dirs == [
        "blocked-group--e0m0--c4096--base",
        "pass-group--e0m0--c4096--base",
    ], smoke_dirs
    for name in smoke_dirs:
        attempts = sorted(p.name for p in (out_dir / "smoke" / name).iterdir())
        assert attempts == ["attempt-1"], (name, attempts)

    by_group = {trial["group"]: trial for trial in summary["trials"]}
    assert by_group["pass-group"]["status"] == "done"
    assert by_group["pass-group"]["speed_metric"] == "decode_tokens_per_second"
    # L07 decode speed uses (predicted_n - 1) / predicted_seconds = 15 / (16 / 48) = 45.0 tok/s.
    assert by_group["pass-group"]["decode_tokens_per_second"] == pytest.approx(45.0, rel=0.05)
    assert by_group["pass-group"]["below_speed_floor"] is False

    assert by_group["slow-group"]["status"] == "done"
    assert by_group["slow-group"]["below_speed_floor"] is True

    assert by_group["blocked-group"]["status"] == "smoke_blocked"
    assert by_group["blocked-group"]["reason"] == "smoke_below_threshold"
    assert by_group["blocked-group"]["run_path"] is None

    studio_report = Path(summary["studio_report"])
    assert studio_report.is_file()
    report_doc = json.loads(studio_report.read_text(encoding="utf-8"))
    assert report_doc["schema_version"] == 3 and len(report_doc["runs"]) == 2
    assert (out_dir / "matrix-summary.json").is_file()

    # Idempotent resume: second run on same --out must NOT execute any trial or smoke calls.
    calls: list[str] = []

    async def fail_if_called(_job_dir: Path, params: dict):
        calls.append(params["model_name"])
        raise AssertionError("resume must not re-run terminal trials")

    resume_deps = MatrixDeps(fail_if_called, _export_real_report, _probes(), settle_seconds=0)
    code2, summary2 = asyncio.run(run_matrix(plan_path, out_dir, resume_deps))
    assert code2 == 3 and summary2["status"] == "partial"
    assert calls == []

