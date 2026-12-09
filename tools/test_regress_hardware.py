from __future__ import annotations

import contextlib
import io
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import regress_hardware  # noqa: E402


class RegressHardwareTests(unittest.TestCase):
    def test_list_reports_platform_compatibility_without_executing(self) -> None:
        called: list[str] = []
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            rc = regress_hardware.main(
                ["--list"],
                host_platform="linux",
                runner=lambda task: (called.append(task) or 0),
            )
        self.assertEqual(rc, 0)
        self.assertEqual(called, [])
        out = buf.getvalue()
        self.assertIn("lan-e2e", out)
        self.assertIn("supported", out)
        self.assertIn("ui-pairing-expiry", out)
        self.assertIn("other-os", out)

    def test_dry_run_filters_profile_by_platform(self) -> None:
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            rc = regress_hardware.main(["--profile", "fast", "--dry-run"], host_platform="linux")
        self.assertEqual(rc, 0)
        out = buf.getvalue()
        self.assertIn("[dry-run] lan-e2e: mise run test:studio:e2e:lan", out)
        self.assertIn("Skipping suites unsupported on linux: ui-engines-ci", out)

        buf_mac = io.StringIO()
        with contextlib.redirect_stdout(buf_mac):
            rc_mac = regress_hardware.main(["--profile", "fast", "--dry-run"], host_platform="darwin")
        self.assertEqual(rc_mac, 0)
        out_mac = buf_mac.getvalue()
        self.assertIn("mise run test:studio:e2e:lan", out_mac)
        self.assertIn("mise run test:studio-ui:engines:ci", out_mac)

    def test_explicit_only_rejects_unknown_or_wrong_platform(self) -> None:
        err_unknown = io.StringIO()
        with contextlib.redirect_stderr(err_unknown):
            rc = regress_hardware.main(["--only", "does-not-exist"], host_platform="darwin")
        self.assertEqual(rc, 2)
        self.assertIn("Unknown hardware suite", err_unknown.getvalue())

        err_os = io.StringIO()
        with contextlib.redirect_stderr(err_os):
            rc = regress_hardware.main(["--only", "ui-pairing-expiry"], host_platform="windows")
        self.assertEqual(rc, 2)
        self.assertIn("requires platform (darwin)", err_os.getvalue())

        for empty_arg in ("", " , "):
            err_empty = io.StringIO()
            with contextlib.redirect_stderr(err_empty):
                rc = regress_hardware.main(["--only", empty_arg], host_platform="darwin")
            self.assertEqual(rc, 2)
            self.assertIn("at least one suite name", err_empty.getvalue())

    def test_fail_fast_and_keep_going_execution(self) -> None:
        executed: list[str] = []

        def fake_runner(task: str) -> int:
            executed.append(task)
            return 1 if task == "test:studio:e2e:lan" else 0

        with contextlib.redirect_stdout(io.StringIO()):
            rc_fast = regress_hardware.main(
                ["--profile", "fast"],
                host_platform="darwin",
                runner=fake_runner,
            )
        self.assertEqual(rc_fast, 1)
        self.assertEqual(executed, ["test:studio:e2e:lan"])

        executed.clear()
        with contextlib.redirect_stdout(io.StringIO()):
            rc_keep = regress_hardware.main(
                ["--profile", "fast", "--keep-going"],
                host_platform="darwin",
                runner=fake_runner,
            )
        self.assertEqual(rc_keep, 1)
        self.assertEqual(executed, ["test:studio:e2e:lan", "test:studio-ui:engines:ci"])


if __name__ == "__main__":
    unittest.main()
