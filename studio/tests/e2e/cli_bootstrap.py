"""Copied to the test's host directory as sitecustomize.py by NewEnv."""

import importlib.util
import platform
from pathlib import Path

if importlib.util.find_spec("inferyard") is not None:
    try:
        # Patch linux_environment BEFORE importing inferyard.runtime.lock (which imports
        # inferyard.platforms.identity) so every binding of environment_snapshot sees it.
        if platform.system() == "Linux":
            import inferyard.platforms.linux_environment as linux_env_mod

            _orig_linux_snapshot = linux_env_mod.environment_snapshot

            def _e2e_linux_snapshot(*args, **kwargs):
                snap = _orig_linux_snapshot(*args, **kwargs)
                if snap.get("ac_online") is None:
                    snap["ac_online"] = True
                if snap.get("profile") is None:
                    snap["profile"] = "performance"
                if snap.get("governor") is None:
                    snap["governor"] = "performance"
                if snap.get("epp") is None:
                    snap["epp"] = "performance"
                return snap

            linux_env_mod.environment_snapshot = _e2e_linux_snapshot

        import inferyard.runtime.lock as locking

        root = Path(__file__).resolve().parent
        locking.LOCK_PATH = root / "host.lock"
        locking.STATE_PATH = root / "host-state.json"
    except Exception:
        raise SystemExit("Studio E2E could not isolate CLI host files") from None
