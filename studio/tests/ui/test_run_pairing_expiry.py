"""Unit checks for run_pairing_expiry.py (no native macOS window required)."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import run_pairing_expiry  # noqa: E402


class TestRunPairingExpiry(unittest.TestCase):
    def test_xcode_command_targets_pairing_expiry_suite(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            cmd = run_pairing_expiry.xcode_command(root / "out", root / "dd")
            self.assertIn("-only-testing:PreviewUITests/PairingExpiryRealUITests", cmd)
            self.assertIn("600", cmd)

    def test_prepare_environment_writes_isolated_settings(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "run"
            out.mkdir()
            fake_cli = Path(tmp) / "inferyard"
            fake_cli.write_text("#!/bin/sh\n", encoding="utf-8")
            with mock.patch.object(run_pairing_expiry.subprocess, "run") as run_mock:
                home, workspace, py_path = run_pairing_expiry.prepare_environment(out, fake_cli)
            run_mock.assert_called_once()
            settings_path = home / "Library/Application Support/InferYard Studio/settings.json"
            self.assertTrue(settings_path.is_file())
            doc = json.loads(settings_path.read_text(encoding="utf-8"))
            self.assertEqual(doc["inferyard_path"], str(fake_cli))
            self.assertEqual(doc["workspace_root"], str(workspace))
            self.assertFalse(doc["keep_services_on_quit"])
            self.assertTrue((out / "host/sitecustomize.py").is_file())
            self.assertIn(str(out / "host"), str(py_path))


if __name__ == "__main__":
    unittest.main()
