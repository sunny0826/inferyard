"""Run macOS preview UI tests; keep each run's logs and xcresult in a new directory."""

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
    xcode_command,
)

__all__ = ["main", "require_unlocked_desktop", "resolve_derived_data", "xcode_action_command"]


def xcode_action_command(derived_data: Path, *, action: str, output: Path | None = None) -> list[str]:
    return xcode_command(derived_data, action=action, output=output, timeout=600)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output-root", type=Path, default=Path("build/ui-e2e"))
    parser.add_argument("--derived-data", type=Path, default=None, help="shared build cache outside --output-root")
    parser.add_argument("--suite", choices=("daily", "full"), default="daily", help="daily (8 workflows) or full (17)")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--build-only", action="store_true", help="run xcodebuild build-for-testing once")
    mode.add_argument("--test-without-building", action="store_true", help="skip xcodebuild build step")
    args = parser.parse_args()
    if sys.platform != "darwin":
        parser.error("native UI e2e requires macOS, a logged-in desktop session, and Xcode")
    if not args.build_only:
        preflight_desktop(parser, require_unlocked_desktop)

    args.output_root.mkdir(parents=True, exist_ok=True)
    derived_data = resolve_derived_data(args.output_root, args.derived_data)
    derived_data.mkdir(parents=True, exist_ok=True)
    if args.build_only:
        print(f"UI e2e build-for-testing derived data: {derived_data}", flush=True)
        started = time.perf_counter()
        rc = subprocess.run(xcode_action_command(derived_data, action="build-for-testing"), check=False).returncode
        print(f"UI e2e build-for-testing {'passed' if rc == 0 else 'failed'}: {time.perf_counter() - started:.1f}s", flush=True)
        return rc

    output = Path(tempfile.mkdtemp(prefix="run-", dir=args.output_root.resolve()))
    print(f"UI e2e artifacts: {output}\nUI e2e derived data: {derived_data}\nUI e2e suite: {args.suite}", flush=True)
    action = "test-without-building" if args.test_without_building else "test"
    rc = execute_xcode_suite(
        xcode_action_command(derived_data, action=action, output=output),
        dict(os.environ, TEST_RUNNER_INFERYARD_UI_SUITE=args.suite),
        output,
        suite=args.suite,
        label=f"UI e2e ({args.suite})",
        tail_lines=80,
    )
    print(f"Log: {output / 'xcodebuild.log'}\nResult: {output / 'Results.xcresult'}", flush=True)
    return rc


if __name__ == "__main__":
    raise SystemExit(main())
