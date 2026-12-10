from __future__ import annotations

import contextlib
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
import urllib.error
from pathlib import Path
from unittest import mock

TOOLS_DIR = Path(__file__).resolve().parent
REPO_ROOT = TOOLS_DIR.parent
if str(TOOLS_DIR) not in sys.path:
    sys.path.insert(0, str(TOOLS_DIR))

import api_bench  # noqa: E402
import bench_offline  # noqa: E402


def _build_go_cli(dest_dir: Path) -> Path:
    bin_name = "inferyard.exe" if sys.platform == "win32" else "inferyard"
    bin_path = dest_dir / bin_name
    go_cmd = ["go", "build", "-o", str(bin_path), "./cmd/inferyard"]
    if not shutil.which("go") and shutil.which("mise"):
        go_cmd = ["mise", "exec", "--", *go_cmd]
    proc = subprocess.run(
        go_cmd,
        cwd=REPO_ROOT,
        env={**os.environ, "CGO_ENABLED": "0"},
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"failed to build cmd/inferyard: {proc.stderr or proc.stdout}")
    return bin_path


class _FakeHTTPResponse:
    def __init__(self, payload: dict[str, object]) -> None:
        self._raw = json.dumps(payload, ensure_ascii=False).encode("utf-8")

    def read(self) -> bytes:
        return self._raw

    def __enter__(self) -> _FakeHTTPResponse:
        return self

    def __exit__(self, *_exc: object) -> bool:
        return False


class BenchToolsTests(unittest.TestCase):
    _tmp_bin_dir: tempfile.TemporaryDirectory[str]
    _go_bin: Path

    @classmethod
    def setUpClass(cls) -> None:
        cls._tmp_bin_dir = tempfile.TemporaryDirectory(prefix="inferyard-bench-tools-")
        cls._go_bin = _build_go_cli(Path(cls._tmp_bin_dir.name))

    @classmethod
    def tearDownClass(cls) -> None:
        cls._tmp_bin_dir.cleanup()

    def test_tools_do_not_import_python_inferyard_package(self) -> None:
        self.assertNotIn("inferyard", sys.modules)
        self.assertFalse(any(name.startswith("inferyard.") for name in sys.modules))

    def test_bench_offline_load_and_export_without_pythonpath(self) -> None:
        by_name = bench_offline.load("zh-core")
        by_id = bench_offline.load(str(by_name["bundle_id"]))
        self.assertEqual(by_name["bundle_id"], by_id["bundle_id"])
        self.assertEqual(len(by_name["cases"]), len(by_id["cases"]))

        with tempfile.TemporaryDirectory() as tmp:
            local_bundle = Path(tmp) / "local-copy.json"
            local_bundle.write_text(json.dumps(by_name, ensure_ascii=False), encoding="utf-8")
            by_path = bench_offline.load(str(local_bundle))
            self.assertEqual(by_path["bundle_id"], by_name["bundle_id"])

            out_prompts = Path(tmp) / "prompts.json"
            env = {**os.environ, "PYTHONPATH": ""}
            proc = subprocess.run(
                [sys.executable, str(TOOLS_DIR / "bench_offline.py"), "export", "--bundle", "zh-core", "--out", str(out_prompts)],
                cwd=REPO_ROOT,
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(proc.returncode, 0, msg=proc.stderr)
            prompts = json.loads(out_prompts.read_text(encoding="utf-8"))
            self.assertEqual(len(prompts), len(by_name["cases"]))
            self.assertEqual(set(prompts[0].keys()), {"case_id", "prompt"})
            self.assertIn(out_prompts.name, proc.stdout)

    def test_bench_offline_score_batches_once_and_matches_expected_results(self) -> None:
        bundle = bench_offline.load("zh-core")
        cases = bundle["cases"]
        c0, c1, c2 = cases[0], cases[1], cases[2]
        answers_obj = {
            c0["case_id"]: c0["reference_answer"],
            c1["case_id"]: "wrong answer",
            # c2 and remaining cases intentionally missing
        }

        with tempfile.TemporaryDirectory() as tmp:
            answers_file = Path(tmp) / "transcript.json"
            answers_file.write_text(
                json.dumps({"messages": [{"text": "wrapped " + json.dumps(answers_obj, ensure_ascii=False)}]}, ensure_ascii=False),
                encoding="utf-8",
            )
            out_jsonl = Path(tmp) / "scored.jsonl"

            real_run = subprocess.run
            calls = 0

            def counting_run(*a: object, **kw: object) -> subprocess.CompletedProcess[str]:
                nonlocal calls
                calls += 1
                return real_run(*a, **kw)  # type: ignore[arg-type]

            buf = io.StringIO()
            with (
                mock.patch.dict(os.environ, {"INFERYARD_BIN": str(self._go_bin)}),
                mock.patch.object(bench_offline.subprocess, "run", side_effect=counting_run),
                contextlib.redirect_stdout(buf),
            ):
                rc = bench_offline.main([
                    "score",
                    "--bundle",
                    "zh-core",
                    "--answers",
                    str(answers_file),
                    "--label",
                    "demo-model",
                    "--out",
                    str(out_jsonl),
                ])

            self.assertEqual(rc, 0)
            self.assertEqual(calls, 1, "expected a single Go scorer process launch")
            out = buf.getvalue()
            self.assertIn(f"== demo-model (2/{len(cases)} answers found)", out)
            self.assertIn(f"  FAIL {c1['case_id']}: ", out)
            self.assertIn(f"  MISSING {c2['case_id']}", out)

            rows = [json.loads(line) for line in out_jsonl.read_text(encoding="utf-8").splitlines()]
            self.assertEqual(len(rows), len(cases))
            self.assertTrue(rows[0]["pass"])
            self.assertFalse(rows[1]["pass"])
            self.assertIsNone(rows[2]["answer"])
            self.assertFalse(rows[2]["pass"])

    def test_bench_offline_score_subprocess_via_default_go_run_without_pythonpath(self) -> None:
        bundle = bench_offline.load("zh-smoke")
        cases = bundle["cases"]
        answers = {c["case_id"]: c["reference_answer"] for c in cases}

        with tempfile.TemporaryDirectory() as tmp:
            answers_file = Path(tmp) / "answers.json"
            answers_file.write_text(json.dumps(answers, ensure_ascii=False), encoding="utf-8")
            env = {k: v for k, v in os.environ.items() if k != "INFERYARD_BIN"}
            env["PYTHONPATH"] = ""
            proc = subprocess.run(
                [
                    sys.executable,
                    str(TOOLS_DIR / "bench_offline.py"),
                    "score",
                    "--bundle",
                    "zh-smoke",
                    "--answers",
                    str(answers_file),
                    "--label",
                    "smoke-ref",
                ],
                cwd=REPO_ROOT,
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(proc.returncode, 0, msg=proc.stderr)
            self.assertIn(f"== smoke-ref ({len(cases)}/{len(cases)} answers found)", proc.stdout)
            self.assertIn("(100.0%)", proc.stdout)

    def test_api_bench_load_bundle_and_token_budget(self) -> None:
        by_name = api_bench.load_bundle("zh-core")
        by_id = api_bench.load_bundle(str(by_name["bundle_id"]))
        self.assertEqual(by_name["bundle_id"], by_id["bundle_id"])

        base = ["--base-url", "https://api.example.com/v1", "--model", "m", "--api-key-env", "K"]
        self.assertEqual(api_bench.token_budget(api_bench.parse_args([*base, "--bundle", "zh-core"])), 512)
        self.assertEqual(api_bench.token_budget(api_bench.parse_args([*base, "--bundle", "zh-core", "--reasoning"])), 4096)
        self.assertEqual(api_bench.token_budget(api_bench.parse_args([*base, "--bundle", str(by_name["bundle_id"]), "--reasoning"])), 4096)
        self.assertEqual(api_bench.token_budget(api_bench.parse_args([*base, "--bundle", "zh-core", "--max-tokens", "777"])), 777)
        self.assertEqual(api_bench.token_budget(api_bench.parse_args([*base, "--bundle", "/nonexistent/custom.json"])), 1024)

    def test_api_bench_pipeline_batches_scoring_with_mocked_http(self) -> None:
        bundle = api_bench.load_bundle("zh-core")
        cases = bundle["cases"][:4]
        prompt_to_idx = {str(c["prompt"]): idx for idx, c in enumerate(cases)}

        def fake_urlopen(req: object, timeout: float = 0.0) -> _FakeHTTPResponse:
            body = json.loads(req.data.decode("utf-8"))  # type: ignore[attr-defined]
            prompt = body["messages"][0]["content"]
            idx = prompt_to_idx[prompt]
            if idx == 0:
                return _FakeHTTPResponse({
                    "choices": [{"message": {"content": f"<think>draft</think>{cases[0]['reference_answer']}"}, "finish_reason": "stop"}]
                })
            if idx == 1:
                return _FakeHTTPResponse({
                    "choices": [{"message": {"content": "intentionally wrong"}, "finish_reason": "stop"}]
                })
            if idx == 2:
                return _FakeHTTPResponse({
                    "choices": [{"message": {"content": cases[2]["reference_answer"]}, "finish_reason": "length"}]
                })
            raise urllib.error.HTTPError(
                url="https://api.example.com/v1/chat/completions",
                code=400,
                msg="Bad Request",
                hdrs=None,  # type: ignore[arg-type]
                fp=None,
            )

        real_run = subprocess.run
        calls = 0

        def counting_run(*a: object, **kw: object) -> subprocess.CompletedProcess[str]:
            nonlocal calls
            calls += 1
            return real_run(*a, **kw)  # type: ignore[arg-type]

        with tempfile.TemporaryDirectory() as tmp:
            out_jsonl = Path(tmp) / "api-out.jsonl"
            stdout_buf = io.StringIO()
            stderr_buf = io.StringIO()
            with (
                mock.patch.dict(os.environ, {"TEST_API_KEY": "secret", "INFERYARD_BIN": str(self._go_bin)}),
                mock.patch.object(api_bench.urllib.request, "urlopen", side_effect=fake_urlopen),
                mock.patch.object(api_bench.subprocess, "run", side_effect=counting_run),
                contextlib.redirect_stdout(stdout_buf),
                contextlib.redirect_stderr(stderr_buf),
            ):
                rc = api_bench.main([
                    "--base-url", "https://api.example.com/v1",
                    "--model", "mock-model",
                    "--api-key-env", "TEST_API_KEY",
                    "--bundle", "zh-core",
                    "--limit", "4",
                    "--concurrency", "2",
                    "--retries", "0",
                    "--out", str(out_jsonl),
                ])

            self.assertEqual(rc, 0)
            self.assertEqual(calls, 1, "expected a single Go scorer process launch after ThreadPoolExecutor")
            summary = stdout_buf.getvalue()
            self.assertIn("TOTAL", summary)
            self.assertIn("request errors: 1", summary)
            self.assertIn(f"FAIL {cases[2]['case_id']}: complete_output", summary)
            self.assertIn(f"FAIL {cases[3]['case_id']}: http_400", summary)

            rows = [json.loads(line) for line in out_jsonl.read_text(encoding="utf-8").splitlines()]
            self.assertEqual(len(rows), 4)
            self.assertEqual(rows[0]["state"], "pass")
            self.assertEqual(rows[0]["answer"], cases[0]["reference_answer"])
            self.assertEqual(rows[1]["state"], "fail")
            self.assertEqual(rows[2]["state"], "fail")
            self.assertIn("complete_output", rows[2]["failed_rules"])
            self.assertEqual(rows[3]["state"], "error")
            self.assertEqual(rows[3]["error"], "http_400")

    def test_api_bench_missing_key_exits_2(self) -> None:
        err_buf = io.StringIO()
        env = {k: v for k, v in os.environ.items() if k != "MISSING_API_KEY"}
        with mock.patch.dict(os.environ, env, clear=True), contextlib.redirect_stderr(err_buf):
            rc = api_bench.main([
                "--base-url", "https://api.example.com/v1",
                "--model", "mock-model",
                "--api-key-env", "MISSING_API_KEY",
            ])
        self.assertEqual(rc, 2)
        self.assertIn("MISSING_API_KEY", err_buf.getvalue())


if __name__ == "__main__":
    unittest.main()
