"""Unit tests for tools/dev.py and tools/dev_process.py."""

from __future__ import annotations

import io
import json
import os
import signal
import sys
import tempfile
import unittest
from contextlib import redirect_stderr
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import dev  # noqa: E402
import dev_process  # noqa: E402


def _make_symlink(link: Path, target: Path) -> None:
    try:
        link.symlink_to(target)
    except OSError as exc:
        raise unittest.SkipTest(f"symlinks unavailable on this platform: {exc}") from exc


class DevSymlinkRejectionTests(unittest.TestCase):
    def test_safe_subdir_and_prepare_assets_reject_symlinks(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td).resolve()
            outside = root / "outside"
            outside.mkdir()
            state = root / "state"
            state.mkdir()

            linked_sub = state / "assets"
            _make_symlink(linked_sub, outside)
            with self.assertRaises(dev.DevError):
                dev._safe_subdir(state, "assets")
            with self.assertRaises(dev.DevError):
                dev._prepare_assets_root(linked_sub)

            real_assets = root / "real-assets"
            real_assets.mkdir()
            _make_symlink(real_assets / "models", outside)
            with self.assertRaises(dev.DevError):
                dev._prepare_assets_root(real_assets)

    def test_launcher_lock_and_atomic_write_reject_symlinks(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td).resolve()
            target = root / "target.txt"
            target.write_text("orig", encoding="utf-8")

            lock_link = root / "launcher.lock"
            _make_symlink(lock_link, target)
            with self.assertRaises(dev.DevError):
                with dev.launcher_lock(root):
                    pass

            json_link = root / "out.json"
            _make_symlink(json_link, target)
            with self.assertRaises(dev_process.DevError):
                dev_process.atomic_write_json(json_link, {"ok": True})


class DevAssetResolutionTests(unittest.TestCase):
    def test_explicit_and_env_assets_override_shared_worktree(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td).resolve()
            checkout = root / "worktree"
            state = checkout / ".inferyard-dev"
            state.mkdir(parents=True)
            explicit = root / "explicit-assets"
            env_dir = root / "env-assets"

            with patch.dict(os.environ, {"INFERYARD_DEV_ASSETS": str(env_dir)}, clear=False):
                got = dev.resolve_assets_dir(checkout, state, str(explicit))
            self.assertEqual(got, explicit.resolve())
            self.assertTrue((got / "models").is_dir())
            self.assertTrue((got / "engines").is_dir())

            with patch.dict(os.environ, {"INFERYARD_DEV_ASSETS": str(env_dir)}, clear=False):
                got_env = dev.resolve_assets_dir(checkout, state, None)
            self.assertEqual(got_env, env_dir.resolve())
            self.assertTrue((got_env / "models").is_dir())
            self.assertTrue((got_env / "engines").is_dir())

    def test_linked_worktree_reuses_real_main_assets_and_ignores_symlinked_main(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td).resolve()
            main_root = root / "main"
            common_git = main_root / ".git"
            common_git.mkdir(parents=True)
            main_assets = main_root / ".inferyard-dev" / "assets"
            main_assets.mkdir(parents=True)

            wt_root = root / "wt"
            wt_state = wt_root / ".inferyard-dev"
            wt_state.mkdir(parents=True)

            clean_env = {k: v for k, v in os.environ.items() if k != "INFERYARD_DEV_ASSETS"}
            with (
                patch.dict(os.environ, clean_env, clear=True),
                patch.object(dev, "_git_common_dir", return_value=common_git),
            ):
                got = dev.resolve_assets_dir(wt_root, wt_state)
            self.assertEqual(got, main_assets.resolve())
            self.assertTrue((main_assets / "models").is_dir())
            self.assertTrue((main_assets / "engines").is_dir())

            # Replace main assets with a symlink -> linked worktree must fall back locally.
            outside = root / "outside"
            outside.mkdir()
            (main_assets / "models").rmdir()
            (main_assets / "engines").rmdir()
            main_assets.rmdir()
            _make_symlink(main_assets, outside)

            with (
                patch.dict(os.environ, clean_env, clear=True),
                patch.object(dev, "_git_common_dir", return_value=common_git),
            ):
                fallback = dev.resolve_assets_dir(wt_root, wt_state)
            self.assertEqual(fallback, (wt_state / "assets").resolve())
            self.assertTrue((fallback / "models").is_dir())
            self.assertTrue((fallback / "engines").is_dir())


class DevStopRecordedTests(unittest.TestCase):
    def _write_session(self, state_dir: Path, payload: dict[str, object]) -> Path:
        session_file = state_dir / "session.json"
        session_file.write_text(json.dumps(payload), encoding="utf-8")
        return session_file

    def test_stop_recorded_handles_missing_symlink_and_pending_session(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            state = Path(td).resolve()
            self.assertFalse(dev_process.stop_recorded(state))

            self._write_session(state, {"state": "pending", "log": "dev.log"})
            with self.assertRaises(dev_process.DevError):
                dev_process.stop_recorded(state)

            (state / "session.json").unlink()
            outside = state / "outside.json"
            outside.write_text("{}", encoding="utf-8")
            _make_symlink(state / "session.json", outside)
            with self.assertRaises(dev_process.DevError):
                dev_process.stop_recorded(state)

    def test_stop_recorded_never_kills_mismatched_pid_and_verifies_shutdown(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            state = Path(td).resolve()
            profile = state / "profile"
            status_file = state / "status.json"
            status_file.write_text(json.dumps({"pid": 4242, "state": "stopped"}), encoding="utf-8")
            session_file = self._write_session(
                state,
                {
                    "state": "ready",
                    "pid": 4242,
                    "binary": str(state / "inferyard-studio"),
                    "start_id": "1001",
                    "status_file": str(status_file),
                    "profile": str(profile),
                    "log": str(state / "studio.log"),
                },
            )
            with (
                patch.object(dev_process, "identity_matches", return_value=False),
                patch.object(dev_process.os, "kill") as kill_mock,
            ):
                stopped = dev_process.stop_recorded(state)
            self.assertFalse(stopped)
            kill_mock.assert_not_called()
            self.assertFalse(session_file.exists())

    def test_stop_recorded_rejects_unclean_shutdown_and_leftover_engine_owner(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            state = Path(td).resolve()
            profile = state / "profile"
            status_file = state / "status.json"
            status_file.write_text(
                json.dumps({"pid": 4242, "state": "failed", "error": "boom"}), encoding="utf-8"
            )
            session_file = self._write_session(
                state,
                {
                    "state": "ready",
                    "pid": 4242,
                    "binary": str(state / "inferyard-studio"),
                    "start_id": "1001",
                    "status_file": str(status_file),
                    "profile": str(profile),
                },
            )
            with patch.object(dev_process, "identity_matches", return_value=False):
                with self.assertRaises(dev_process.DevError):
                    dev_process.stop_recorded(state)
            self.assertTrue(session_file.exists())

            status_file.write_text(json.dumps({"pid": 4242, "state": "stopped"}), encoding="utf-8")
            owner = profile / "workspace" / "logs" / "engine-owner.json"
            owner.parent.mkdir(parents=True)
            owner.write_text("{}", encoding="utf-8")
            with patch.object(dev_process, "identity_matches", return_value=False):
                with self.assertRaises(dev_process.DevError):
                    dev_process.stop_recorded(state)
            self.assertTrue(session_file.exists())

    def test_stop_recorded_terminates_matching_pid_and_clears_session(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            state = Path(td).resolve()
            profile = state / "profile"
            status_file = state / "status.json"
            status_file.write_text(json.dumps({"pid": 9001, "state": "stopped"}), encoding="utf-8")
            session_file = self._write_session(
                state,
                {
                    "state": "ready",
                    "pid": 9001,
                    "binary": str(state / "inferyard-studio"),
                    "start_id": "9999",
                    "status_file": str(status_file),
                    "profile": str(profile),
                },
            )
            with (
                patch.object(dev_process, "identity_matches", side_effect=[True, False]),
                patch.object(dev_process.os, "kill") as kill_mock,
                patch.object(dev_process.subprocess, "run") as run_mock,
            ):
                stopped = dev_process.stop_recorded(state, timeout=2.0)
            self.assertTrue(stopped)
            self.assertFalse(session_file.exists())
            if os.name == "nt":
                run_mock.assert_called_once()
            else:
                kill_mock.assert_called_once_with(9001, signal.SIGTERM)


class DevProdReadOnlyAssetsTests(unittest.TestCase):
    def test_discovers_prod_workspace_and_extra_model_roots(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td).resolve()
            writable = root / "dev-assets"
            (writable / "models").mkdir(parents=True)
            (writable / "engines").mkdir(parents=True)

            prod_ws = root / "prod-ws"
            prod_models = prod_ws / "models"
            prod_engines = prod_ws / "engines"
            extra_models = root / "omlx-models"
            for d in (prod_models, prod_engines, extra_models):
                d.mkdir(parents=True)

            settings = root / "settings.json"
            settings.write_text(
                json.dumps(
                    {
                        "workspace_root": str(prod_ws),
                        "extra_models_roots": [str(extra_models), str(prod_models), str(root / "missing")],
                    }
                ),
                encoding="utf-8",
            )
            ro_models, ro_engines = dev.discover_prod_readonly_assets(
                writable, settings_path=settings, default_workspace=root / "unused"
            )
            self.assertEqual(ro_models, [prod_models.resolve(), extra_models.resolve()])
            self.assertEqual(ro_engines, [prod_engines.resolve()])

            # When writable_assets points directly to prod_ws, prod models/engines are excluded
            # from read-only while extra_models_roots stays read-only.
            ro_models_same, ro_engines_same = dev.discover_prod_readonly_assets(
                prod_ws, settings_path=settings, default_workspace=root / "unused"
            )
            self.assertEqual(ro_models_same, [extra_models.resolve()])
            self.assertEqual(ro_engines_same, [])

    def test_falls_back_to_default_workspace_and_rejects_symlinks(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td).resolve()
            writable = root / "dev-assets"
            (writable / "models").mkdir(parents=True)
            (writable / "engines").mkdir(parents=True)

            default_ws = root / "default-ws"
            default_models = default_ws / "models"
            default_models.mkdir(parents=True)
            outside = root / "outside"
            outside.mkdir()
            _make_symlink(default_ws / "engines", outside)

            ro_models, ro_engines = dev.discover_prod_readonly_assets(
                writable,
                settings_path=root / "missing-settings.json",
                default_workspace=default_ws,
            )
            self.assertEqual(ro_models, [default_models.resolve()])
            self.assertEqual(ro_engines, [])

    def test_isolated_flag_and_env_toggle(self) -> None:
        with patch.dict(os.environ, {"INFERYARD_DEV_ISOLATED": "1"}, clear=False):
            self.assertTrue(dev._is_isolated_mode(False))
        with patch.dict(os.environ, {"INFERYARD_DEV_ISOLATED": ""}, clear=False):
            self.assertFalse(dev._is_isolated_mode(False))
            self.assertTrue(dev._is_isolated_mode(True))
        with redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            dev.main(["stop", "--isolated"])


class DevPureGoLauncherTests(unittest.TestCase):
    def test_ensure_workspace_initializes_with_go_cli_without_uv(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td).resolve()
            profile = root / "profile"
            profile.mkdir()

            def fake_run(args: list[str], *, cwd: Path, env: dict[str, str] | None = None, **_: object):
                self.assertEqual(args[:5], ["go", "run", "./cmd/inferyard", "init", "--out"])
                self.assertEqual(cwd, root)
                assert env is not None
                self.assertEqual(env["CGO_ENABLED"], "0")
                self.assertEqual(env["GOWORK"], "off")
                self.assertEqual(env["GOFLAGS"], "-mod=readonly")
                ws = Path(args[5])
                ws.mkdir(parents=True, exist_ok=True)
                (ws / "preparation.json").write_text(
                    json.dumps({"kind": "community_init.v1", "schema_version": 3}),
                    encoding="utf-8",
                )

            with patch.object(dev, "_run", side_effect=fake_run) as run_mock:
                workspace = dev.ensure_workspace(root, profile)
                self.assertEqual(workspace, profile / "workspace")
                run_mock.assert_called_once()
                # Second call short-circuits when preparation.json is already present.
                self.assertEqual(dev.ensure_workspace(root, profile), workspace)
                run_mock.assert_called_once()

    def test_launch_studio_omits_dev_cli_flag_and_session_cli_field(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td).resolve()
            state = root / ".inferyard-dev"
            state.mkdir()
            binary = state / "inferyard-studio"
            binary.write_text("", encoding="utf-8")
            profile = state / "profile"
            assets = state / "assets"
            ro_model = root / "prod-models"
            ro_engine = root / "prod-engines"
            for d in (profile, assets, ro_model, ro_engine):
                d.mkdir(parents=True)

            captured_args: list[str] = []

            class FakeProc:
                pid = 7777

                def poll(self) -> int | None:
                    return None

            def fake_popen(args: list[str], **_: object) -> FakeProc:
                captured_args.extend(args)
                status_file = Path(args[args.index("--dev-status") + 1])
                status_file.write_text(json.dumps({"state": "ready", "pid": 7777}), encoding="utf-8")
                return FakeProc()

            with (
                patch.object(dev_process.subprocess, "Popen", side_effect=fake_popen),
                patch.object(
                    dev_process,
                    "process_identity",
                    return_value=(dev_process.normalize_exe_path(str(binary)), "start-7777"),
                ),
            ):
                record = dev_process.launch_studio(
                    root, state, binary, profile, assets, "feat-pure-go",
                    readonly_assets=([ro_model], [ro_engine]),
                    ready_timeout=2.0,
                )

            self.assertEqual(captured_args[0], str(binary))
            self.assertIn("--dev-profile", captured_args)
            self.assertIn("--dev-assets", captured_args)
            self.assertIn("--dev-ro-models", captured_args)
            self.assertIn("--dev-ro-engines", captured_args)
            self.assertIn("--dev-label", captured_args)
            self.assertIn("--dev-status", captured_args)
            for arg in captured_args:
                self.assertNotIn("dev-cli", arg)
            self.assertNotIn("cli", record)
            session = json.loads((state / "session.json").read_text(encoding="utf-8"))
            self.assertNotIn("cli", session)
            self.assertEqual(session["state"], "ready")


if __name__ == "__main__":
    unittest.main()
