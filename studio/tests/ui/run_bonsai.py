"""Run local-only real macOS window UI E2E against existing local Bonsai 2.5 assets (not in CI)."""

from __future__ import annotations

import argparse
import os
import shutil
from pathlib import Path

from bonsai_stage import StagedBonsai, stage_local_bonsai, verify_host_bonsai_unchanged
from ui_runner_common import (
    add_real_ui_args,
    bootstrap_cli_workspace,
    execute_xcode_suite,
    prepare_real_ui_session,
    terminate_workspace_processes,
    write_studio_settings,
    xcode_command,
)

PASS_MARKER = "Test Case '-[PreviewUITests.BonsaiRealUITests testRealBonsaiStudioLifecycle]' passed"
__all__ = ["PASS_MARKER", "StagedBonsai", "main", "prepare_environment", "stage_local_bonsai", "verify_host_bonsai_unchanged"]


def prepare_environment(
    output: Path, cli: Path, *, engine_override: Path | None = None, model_override: Path | None = None, host_home: Path | None = None
) -> tuple[Path, Path, Path, StagedBonsai]:
    workspace, host_lock_dir = bootstrap_cli_workspace(output, cli)
    staged = stage_local_bonsai(
        workspace, engine_override=engine_override, model_override=model_override,
        home=host_home if host_home is not None else Path.home(),
    )
    home = output / "home"
    write_studio_settings(home, workspace, keep_services_on_quit=False)
    return home, workspace, host_lock_dir, staged


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    add_real_ui_args(parser, Path("build/bonsai-ui-e2e"))
    parser.add_argument("--engine", type=Path, default=None, help="PrismML llama-cpp dir or binary")
    parser.add_argument("--model", type=Path, default=None, help="Bonsai 2.5 GGUF file or dir")
    args = parser.parse_args()
    cli, output, derived_data, app = prepare_real_ui_session(
        parser, args,
        darwin_error="local Bonsai native UI E2E requires macOS, an unlocked desktop, and Xcode",
        bundle_id_prefix="local.inferyard.studio-bonsai-ui",
    )
    try:
        home, workspace, host_lock_dir, staged = prepare_environment(output, cli, engine_override=args.engine, model_override=args.model)
    except FileNotFoundError as exc:
        shutil.rmtree(output, ignore_errors=True)
        parser.error(str(exc))

    try:
        print(
            f"Bonsai real UI E2E artifacts: {output}\n"
            f"Staged primary Bonsai model: {staged.chosen_model_filename}\n"
            f"Staged PrismML engine prefix: {staged.engine_prefix}",
            flush=True,
        )
        env = dict(
            os.environ,
            TEST_RUNNER_INFERYARD_BONSAI_UI_APP=str(app),
            TEST_RUNNER_INFERYARD_BONSAI_UI_HOME=str(home),
            TEST_RUNNER_INFERYARD_BONSAI_UI_HOST_LOCK_DIR=str(host_lock_dir),
            TEST_RUNNER_INFERYARD_BONSAI_UI_MODEL=staged.chosen_model_filename,
            TEST_RUNNER_INFERYARD_BONSAI_UI_ALL_MODELS=",".join(staged.all_model_filenames),
            TEST_RUNNER_INFERYARD_BONSAI_UI_ENGINE_PREFIX=staged.engine_prefix,
        )
        return execute_xcode_suite(
            xcode_command(derived_data, output=output, only_testing="PreviewUITests/BonsaiRealUITests", timeout=1200),
            env, output, suite="bonsai-real", label="Bonsai real UI E2E",
            pass_marker=PASS_MARKER, test_name="BonsaiRealUITests", workspace_for_report=workspace,
            extra_manifest={
                "model": staged.chosen_model_filename, "all_models": list(staged.all_model_filenames),
                "engine_prefix": staged.engine_prefix, "app": str(app),
            },
        )
    finally:
        terminate_workspace_processes(workspace)
        if not args.keep_workspace:
            shutil.rmtree(workspace, ignore_errors=True)
            shutil.rmtree(home / ".cache", ignore_errors=True)
        verify_host_bonsai_unchanged(staged)


if __name__ == "__main__":
    raise SystemExit(main())
