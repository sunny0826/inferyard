"""Regression tests for tools/model_e2e full Draft 2020-12 schema validation."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(REPO_ROOT / "tools" / "model_e2e"))

import ci_model_e2e  # noqa: E402


def _build_go_cli(out_dir: Path) -> Path:
    ext = ".exe" if os.name == "nt" else ""
    cli_bin = out_dir / f"inferyard{ext}"
    go_bin = shutil.which("go")
    cmd = (
        [go_bin, "build", "-o", str(cli_bin), "./cmd/inferyard"]
        if go_bin
        else ["mise", "exec", "--", "go", "build", "-o", str(cli_bin), "./cmd/inferyard"]
    )
    res = subprocess.run(
        cmd,
        cwd=REPO_ROOT,
        env={**os.environ, "CGO_ENABLED": "0"},
        capture_output=True,
        text=True,
        check=False,
    )
    if res.returncode != 0:
        raise RuntimeError(f"go build ./cmd/inferyard failed: {res.stderr}")
    return cli_bin


class TestModelE2ESchemaValidation(unittest.TestCase):
    def test_validate_studio_enforces_const_and_nested_schema_constraints(self) -> None:
        run_a = REPO_ROOT / "internal" / "reporting" / "testdata" / "sealed_run"
        run_b = REPO_ROOT / "internal" / "reporting" / "testdata" / "sealed_run_b"
        self.assertTrue((run_a / "manifest.json").is_file())
        self.assertTrue((run_b / "manifest.json").is_file())

        prev_cli = ci_model_e2e._CLI_BIN
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            ci_model_e2e._CLI_BIN = _build_go_cli(tmp_path)
            try:
                report_dir = tmp_path / "report"
                ci_model_e2e.cli(["report", "--runs", str(run_a), str(run_b), "--out", str(report_dir)])

                doc, digest = ci_model_e2e.validate_studio(report_dir, [run_a, run_b])
                self.assertEqual(doc["kind"], "studio-report.v1")
                self.assertEqual(len(digest), 64)

                # Mutating a const field (kind) must fail full schema validation.
                studio_path = report_dir / "studio.json"
                bad_kind = dict(doc, kind="invalid-kind")
                studio_path.write_text(json.dumps(bad_kind, ensure_ascii=False), encoding="utf-8")
                with self.assertRaises(SystemExit) as ctx_kind:
                    ci_model_e2e.validate_studio(report_dir, [run_a, run_b])
                self.assertIn("schema validation", str(ctx_kind.exception).lower())

                # Mutating a nested field type must also fail full schema validation.
                bad_nested = json.loads(json.dumps(doc))
                bad_nested["runs"][0]["dashboard"]["quality"]["denominator"] = "not-an-integer"
                studio_path.write_text(json.dumps(bad_nested, ensure_ascii=False), encoding="utf-8")
                with self.assertRaises(SystemExit) as ctx_nested:
                    ci_model_e2e.validate_studio(report_dir, [run_a, run_b])
                self.assertIn("schema validation", str(ctx_nested.exception).lower())
            finally:
                ci_model_e2e._CLI_BIN = prev_cli


if __name__ == "__main__":
    unittest.main()
