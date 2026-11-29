"""Run local-only real macOS window UI E2E verifying 5-minute idle pairing expiry (not in CI)."""

from __future__ import annotations

import argparse
import json
import os
import plistlib
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from run import require_unlocked_desktop, resolve_derived_data
from run_polystrata import build_local_studio_app, default_cli_path, terminate_workspace_processes

PASS_MARKER = (
    "Test Case '-[PreviewUITests.PairingExpiryRealUITests "
    "testRealPairingDialogIdleAcrossFiveMinuteExpiry]' passed"
)


def prepare_environment(output: Path, cli: Path) -> tuple[Path, Path, Path]:
    host_dir = output / "host"
    host_dir.mkdir(parents=True, exist_ok=True)
    bootstrap = Path(__file__).resolve().parents[1] / "e2e/cli_bootstrap.py"
    shutil.copyfile(bootstrap, host_dir / "sitecustomize.py")
    existing_py = os.environ.get("PYTHONPATH", "").strip()
    python_path = f"{host_dir}{os.pathsep}{existing_py}" if existing_py else str(host_dir)

    workspace = output / "workspace"
    cli_env = dict(os.environ, PYTHONPATH=python_path)
    subprocess.run([str(cli), "init", "--out", str(workspace)], env=cli_env, check=True)

    home = output / "home"
    settings_dir = home / "Library/Application Support/InferYard Studio"
    settings_dir.mkdir(parents=True, exist_ok=True)
    settings_dir.chmod(0o700)
    settings = {
        "inferyard_path": str(cli),
        "workspace_root": str(workspace),
        "keep_services_on_quit": False,
    }
    settings_path = settings_dir / "settings.json"
    settings_path.write_text(json.dumps(settings, indent=2) + "\n", encoding="utf-8")
    settings_path.chmod(0o600)
    return home, workspace, Path(python_path)


def xcode_command(output: Path, derived_data: Path) -> list[str]:
    return [
        "xcodebuild",
        "test",
        "-project",
        str(Path(__file__).parent / "PreviewUI.xcodeproj"),
        "-scheme",
        "PreviewUI",
        "-destination",
        "platform=macOS",
        "-derivedDataPath",
        str(derived_data),
        "-resultBundlePath",
        str(output / "Results.xcresult"),
        "-parallel-testing-enabled",
        "NO",
        "-only-testing:PreviewUITests/PairingExpiryRealUITests",
        "-test-timeouts-enabled",
        "YES",
        "-default-test-execution-time-allowance",
        "600",
        "-maximum-test-execution-time-allowance",
        "600",
    ]


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--app", type=Path, default=None, help="prebuilt InferYard Studio.app")
    parser.add_argument("--cli", type=Path, default=None, help="inferyard CLI executable")
    parser.add_argument("--output-root", type=Path, default=Path("build/pairing-expiry-ui-e2e"))
    parser.add_argument("--derived-data", type=Path, default=None)
    parser.add_argument(
        "--expiry-timeout",
        type=int,
        default=340,
        help="seconds to wait for the real 5-minute pairing code to expire (default: 340)",
    )
    parser.add_argument("--keep-workspace", action="store_true")
    args = parser.parse_args()

    if sys.platform != "darwin":
        parser.error("real pairing expiry UI E2E requires macOS, an unlocked desktop, and Xcode")
    cli = (args.cli or default_cli_path()).expanduser().resolve()
    if not cli.is_file():
        parser.error(f"CLI executable is missing: {cli} (run `mise run cli:sync` first)")
    try:
        require_unlocked_desktop()
    except (
        OSError,
        TypeError,
        ValueError,
        plistlib.InvalidFileException,
        subprocess.SubprocessError,
    ) as exc:
        parser.error(f"desktop preflight failed: {exc}")

    args.output_root.mkdir(parents=True, exist_ok=True)
    output = Path(tempfile.mkdtemp(prefix="run-", dir=args.output_root.resolve()))
    derived_data = resolve_derived_data(args.output_root, args.derived_data)
    derived_data.mkdir(parents=True, exist_ok=True)
    studio_dir = Path(__file__).resolve().parents[2]
    app = args.app.expanduser().resolve() if args.app else build_local_studio_app(studio_dir, output)
    if not app.is_dir():
        parser.error(f"Studio .app bundle is missing: {app}")
    if args.app is None:
        plist_path = app / "Contents/Info.plist"
        plist_doc = plistlib.loads(plist_path.read_bytes())
        plist_doc["CFBundleIdentifier"] = f"local.inferyard.studio-pairing-ui.{output.name}"
        plist_path.write_bytes(plistlib.dumps(plist_doc))

    home, workspace, python_path = prepare_environment(output, cli)
    log = output / "xcodebuild.log"
    exit_code = 1
    try:
        print(f"Pairing expiry real UI E2E artifacts: {output}", flush=True)
        print("Waiting across real 5-minute pairing TTL on idle native window (~5m10s)...", flush=True)
        env = dict(
            os.environ,
            TEST_RUNNER_INFERYARD_PAIRING_UI_APP=str(app),
            TEST_RUNNER_INFERYARD_PAIRING_UI_HOME=str(home),
            TEST_RUNNER_INFERYARD_PAIRING_UI_PYTHONPATH=str(python_path),
            TEST_RUNNER_INFERYARD_PAIRING_EXPIRY_TIMEOUT=str(args.expiry_timeout),
        )
        with log.open("w") as stream:
            started = time.perf_counter()
            result = subprocess.run(
                xcode_command(output, derived_data),
                stdout=stream,
                stderr=subprocess.STDOUT,
                check=False,
                env=env,
            )
            elapsed = time.perf_counter() - started
        log_text = log.read_text(errors="replace")
        exit_code = result.returncode
        if exit_code == 0 and PASS_MARKER not in log_text:
            exit_code = 65
            print("PairingExpiryRealUITests did not report a passing result", flush=True)
        manifest = {
            "suite": "pairing-expiry-real",
            "elapsed_seconds": elapsed,
            "exit_code": exit_code,
            "app": str(app),
            "workspace": str(workspace),
        }
        (output / "run.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
        status = "passed" if exit_code == 0 else "failed"
        print(f"Pairing expiry real UI E2E {status}; elapsed: {elapsed:.1f}s", flush=True)
        if exit_code:
            lines = log_text.splitlines()
            failures = [line for line in lines[:-200] if ": error:" in line]
            print("\n".join([*failures, *lines[-200:]]))
        return exit_code
    finally:
        terminate_workspace_processes(workspace)
        if not args.keep_workspace:
            shutil.rmtree(workspace, ignore_errors=True)
            if args.app is None:
                shutil.rmtree(output / "app", ignore_errors=True)


if __name__ == "__main__":
    raise SystemExit(main())
