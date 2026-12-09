"""Run macOS UI smoke against a packaged production app and a real E2E report."""

from __future__ import annotations

import argparse
import os
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from ui_runner_common import (
    execute_xcode_suite,
    preflight_desktop,
    require_unlocked_desktop,
    resolve_derived_data,
    write_studio_settings,
    xcode_command as _xcode_command,
)

PASS_MARKER = "Test Case '-[PreviewUITests.ReleaseUITests testProductionPagesAndRealReport]' passed"


def prepare_home(output: Path, e2e_root: Path, cli: Path) -> tuple[Path, Path]:
    home, workspace = output / "home", e2e_root / "workspace"
    write_studio_settings(home, cli, workspace)
    return home, workspace


def xcode_command(
    output: Path | None,
    derived_data: Path,
    *,
    test_without_building: bool = False,
    build_only: bool = False,
) -> list[str]:
    if build_only:
        return _xcode_command(derived_data, action="build-for-testing", output=None, timeout=600)
    return _xcode_command(
        derived_data,
        action="test-without-building" if test_without_building else "test",
        output=output,
        only_testing="PreviewUITests/ReleaseUITests",
        timeout=300,
    )


def execute(command: list[str], env: dict[str, str], output: Path, report: Path) -> int:
    print(f"Production UI smoke artifacts: {output}", flush=True)
    return execute_xcode_suite(
        command, env, output, suite="release", label="Production UI smoke",
        pass_marker=PASS_MARKER, test_name="ReleaseUITests",
        extra_manifest={"app": env["TEST_RUNNER_INFERYARD_RELEASE_APP"], "report": str(report)},
        runner=subprocess.run,
    )


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--app", type=Path, default=None)
    parser.add_argument("--e2e-root", type=Path, default=None)
    parser.add_argument("--cli", type=Path, default=None)
    parser.add_argument("--output-root", type=Path, default=Path("build/release-ui-e2e"))
    parser.add_argument("--derived-data", type=Path, default=None, help="shared build cache outside --output-root")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--build-only", action="store_true", help="run xcodebuild build-for-testing once")
    mode.add_argument("--test-without-building", action="store_true", help="skip xcodebuild build step")
    args = parser.parse_args()
    if sys.platform != "darwin":
        parser.error("production UI smoke requires macOS, a logged-in desktop, and Xcode")
    args.output_root.mkdir(parents=True, exist_ok=True)
    derived_data = resolve_derived_data(args.output_root, args.derived_data)
    derived_data.mkdir(parents=True, exist_ok=True)
    if args.build_only:
        print(f"UI e2e build-for-testing derived data: {derived_data}", flush=True)
        started = time.perf_counter()
        rc = subprocess.run(xcode_command(None, derived_data, build_only=True), check=False).returncode
        print(f"UI e2e build-for-testing {'passed' if rc == 0 else 'failed'}: {time.perf_counter() - started:.1f}s", flush=True)
        return rc
    if args.app is None or args.e2e_root is None or args.cli is None:
        parser.error("--app, --e2e-root, and --cli are required unless --build-only is set")
    app, e2e_root, cli = args.app.resolve(), args.e2e_root.resolve(), args.cli.resolve()
    if not app.is_dir():
        parser.error(f"packaged .app is missing: {app}")
    if not cli.is_file():
        parser.error(f"CLI executable is missing: {cli}")
    reports = sorted(e2e_root.glob("workspace/reports/*/studio.json"))
    if len(reports) != 1:
        parser.error(f"expected one real E2E studio.json, found {len(reports)}")
    preflight_desktop(parser, require_unlocked_desktop)

    output = Path(tempfile.mkdtemp(prefix="run-", dir=args.output_root.resolve()))
    home, workspace = prepare_home(output, e2e_root, cli)
    env = dict(
        os.environ,
        TEST_RUNNER_INFERYARD_RELEASE_APP=str(app),
        TEST_RUNNER_INFERYARD_RELEASE_HOME=str(home),
        TEST_RUNNER_INFERYARD_RELEASE_WORKSPACE=str(workspace),
    )
    return execute(xcode_command(output, derived_data, test_without_building=args.test_without_building), env, output, reports[0])


if __name__ == "__main__":
    raise SystemExit(main())
