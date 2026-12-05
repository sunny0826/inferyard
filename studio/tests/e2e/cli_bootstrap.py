"""Copied to the test's host directory as sitecustomize.py by NewEnv."""

import importlib.util
import os
import platform
import socket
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

        if os.environ.get("INFERYARD_E2E_EPHEMERAL_PORTS") == "1":
            import inferyard.node.service_probe as service_probe

            def _e2e_ephemeral_port(
                start: int = 48857, *, reserved=(), lan_access: bool = False
            ) -> int:
                for _ in range(32):
                    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as probe:
                        probe.bind(("127.0.0.1", 0))
                        port = int(probe.getsockname()[1])
                    if port not in reserved and service_probe.is_port_available(
                        port, lan_access=lan_access
                    ):
                        return port
                raise OSError("no free ephemeral loopback port")

            service_probe.allocate_port = _e2e_ephemeral_port

        import inferyard.runtime.lock as locking

        root = Path(__file__).resolve().parent
        locking.LOCK_PATH = root / "host.lock"
        locking.STATE_PATH = root / "host-state.json"
    except Exception:
        raise SystemExit("Studio E2E could not isolate CLI host files") from None
