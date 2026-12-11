"""Run local-only real macOS window UI E2E verifying 5-minute idle pairing expiry (not in CI)."""

from __future__ import annotations

import argparse
import os
import shutil
from pathlib import Path

from ui_runner_common import (
    add_real_ui_args,
    bootstrap_cli_workspace,
    execute_xcode_suite,
    prepare_real_ui_session,
    terminate_workspace_processes,
    write_studio_settings,
    xcode_command,
)

PASS_MARKER = (
    "Test Case '-[PreviewUITests.PairingExpiryRealUITests "
    "testRealPairingDialogIdleAcrossFiveMinuteExpiry]' passed"
)


def prepare_environment(output: Path, cli: Path) -> tuple[Path, Path, Path]:
    workspace, host_lock_dir = bootstrap_cli_workspace(output, cli)
    home = output / "home"
    write_studio_settings(home, workspace, keep_services_on_quit=False)
    return home, workspace, host_lock_dir


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    add_real_ui_args(parser, Path("build/pairing-expiry-ui-e2e"))
    parser.add_argument("--expiry-timeout", type=int, default=340, help="seconds to wait for 5-minute expiry")
    args = parser.parse_args()
    cli, output, derived_data, app = prepare_real_ui_session(
        parser, args,
        darwin_error="real pairing expiry UI E2E requires macOS, an unlocked desktop, and Xcode",
        bundle_id_prefix="local.inferyard.studio-pairing-ui",
    )
    home, workspace, host_lock_dir = prepare_environment(output, cli)
    try:
        print(f"Pairing expiry real UI E2E artifacts: {output}\nWaiting across real 5-minute pairing TTL (~5m10s)...", flush=True)
        env = dict(
            os.environ,
            TEST_RUNNER_INFERYARD_PAIRING_UI_APP=str(app),
            TEST_RUNNER_INFERYARD_PAIRING_UI_HOME=str(home),
            TEST_RUNNER_INFERYARD_PAIRING_UI_HOST_LOCK_DIR=str(host_lock_dir),
            TEST_RUNNER_INFERYARD_PAIRING_EXPIRY_TIMEOUT=str(args.expiry_timeout),
        )
        return execute_xcode_suite(
            xcode_command(derived_data, output=output, only_testing="PreviewUITests/PairingExpiryRealUITests", timeout=600),
            env, output, suite="pairing-expiry-real", label="Pairing expiry real UI E2E",
            pass_marker=PASS_MARKER, test_name="PairingExpiryRealUITests",
            extra_manifest={"app": str(app), "workspace": str(workspace)}, elapsed_label="elapsed",
        )
    finally:
        terminate_workspace_processes(workspace)
        if not args.keep_workspace:
            shutil.rmtree(workspace, ignore_errors=True)
            if args.app is None:
                shutil.rmtree(output / "app", ignore_errors=True)


if __name__ == "__main__":
    raise SystemExit(main())
