"""Confirm recovery of a dirty host lock left by a node service process that is already gone.

Mirrors Studio's local rule: a dirty marker is only confirmed for a run bound to a different,
newly started service process, and only once the recorded process is gone. The runner's
``verify_manual_recovery`` still enforces every identity check.
"""

from __future__ import annotations

from inferyard.application.types import CommandRequest
from inferyard.errors import PreflightError
from inferyard.platforms.identity import process_start_ticks
from inferyard.runtime import lock
from inferyard.runtime.host_files import decode, read_bytes, validate_state
from inferyard.runtime.local_host import require_gone

RECOVERY_NOTE = "node_replaced_service_process"


def recovery_fields(endpoint: dict) -> dict:
    """Return ``recovery_confirm``/``recovery_note`` for a run on ``endpoint``, or ``{}``."""
    try:
        raw = read_bytes(lock.STATE_PATH)
        state = validate_state(decode(raw)) if raw is not None else None
    except PreflightError, OSError, ValueError:
        return {}
    if not state or not state.get("dirty") or not state.get("dirty_token"):
        return {}
    old = (state.get("server_pid"), state.get("process_start_ticks"))
    if old == (endpoint.get("server_pid"), endpoint.get("process_start_ticks")):
        return {}
    try:
        if process_start_ticks(old[0]) == old[1]:
            return {}
    except PreflightError as exc:
        if str(exc) != "service_process_unavailable":
            return {}
    except TypeError, ValueError:
        return {}
    if "local_service" in state:
        try:
            require_gone(state["local_service"]["service"], process_start_ticks)
        except PreflightError:
            return {}
    return {"recovery_confirm": state["dirty_token"], "recovery_note": RECOVERY_NOTE}


def run_request(config, output_root, endpoint: dict) -> CommandRequest:
    """Build the node's run request, confirming a dirty marker left by a gone service process."""
    return CommandRequest(
        "run", config=config, output_root=output_root, **recovery_fields(endpoint)
    )
