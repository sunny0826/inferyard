"""Unit tests for pure-Go UI runner helpers in studio/tests/ui/ui_runner_common.py."""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import run_pairing_expiry
import ui_runner_common


class TestUIRunnerCommon(unittest.TestCase):
    def test_build_local_go_cli_compiles_go_cmd_inferyard_with_cgo_disabled(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            output = Path(td).resolve()
            with patch.object(
                ui_runner_common.subprocess,
                "run",
                return_value=subprocess.CompletedProcess(["go"], 0),
            ) as run_mock:
                cli = ui_runner_common.build_local_go_cli(output, repo_root=output)

            expected_name = "inferyard.exe" if sys.platform == "win32" else "inferyard"
            expected_bin = (output / "bin" / expected_name).resolve()
            self.assertEqual(cli, expected_bin)
            cmd = run_mock.call_args.args[0]
            self.assertEqual(cmd, ["go", "build", "-o", str(output / "bin" / expected_name), "./cmd/inferyard"])
            self.assertEqual(run_mock.call_args.kwargs["cwd"], output)
            self.assertEqual(run_mock.call_args.kwargs["env"]["CGO_ENABLED"], "0")

    def test_resolve_cli_path_validates_explicit_and_builds_when_omitted(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            output = Path(td).resolve()
            explicit = output / "my-inferyard"
            explicit.write_text("", encoding="utf-8")
            self.assertEqual(ui_runner_common.resolve_cli_path(explicit, output), explicit.resolve())

            with self.assertRaises(FileNotFoundError):
                ui_runner_common.resolve_cli_path(output / "missing-cli", output)

            built = output / "bin/inferyard"
            with patch.object(ui_runner_common, "build_local_go_cli", return_value=built) as build_mock:
                self.assertEqual(ui_runner_common.resolve_cli_path(None, output), built)
            build_mock.assert_called_once_with(output, repo_root=ui_runner_common.REPO_ROOT)

    def test_bootstrap_cli_workspace_isolates_host_lock_dir_without_sitecustomize(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            output = Path(td).resolve()
            cli = output / "bin/inferyard"
            with patch.object(
                ui_runner_common.subprocess,
                "run",
                return_value=subprocess.CompletedProcess([str(cli)], 0),
            ) as run_mock:
                workspace, host_dir = ui_runner_common.bootstrap_cli_workspace(output, cli)

            self.assertEqual(workspace, output / "workspace")
            self.assertEqual(host_dir, (output / "host").resolve())
            self.assertTrue(host_dir.is_dir())
            self.assertFalse((host_dir / "sitecustomize.py").exists())
            self.assertEqual(
                run_mock.call_args.args[0],
                [str(cli), "init", "--out", str(workspace)],
            )
            env = run_mock.call_args.kwargs["env"]
            self.assertEqual(env["INFERYARD_HOST_LOCK_DIR"], str(host_dir))
            self.assertNotIn("sitecustomize.py", env.get("PYTHONPATH", ""))

    def test_write_studio_settings_and_pairing_prepare_omit_inferyard_path(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            output = Path(td).resolve()
            cli = output / "bin/inferyard"
            with patch.object(
                ui_runner_common.subprocess,
                "run",
                return_value=subprocess.CompletedProcess([str(cli)], 0),
            ):
                home, workspace, host_lock_dir = run_pairing_expiry.prepare_environment(output, cli)

            self.assertEqual(host_lock_dir, (output / "host").resolve())
            settings_path = home / "Library/Application Support/InferYard Studio/settings.json"
            settings = json.loads(settings_path.read_text(encoding="utf-8"))
            self.assertEqual(settings, {"workspace_root": str(workspace), "keep_services_on_quit": False})
            self.assertNotIn("inferyard_path", settings)


if __name__ == "__main__":
    unittest.main()
