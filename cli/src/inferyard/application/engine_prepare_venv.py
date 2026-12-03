"""Application handler for managed Python venv engine preparation and in-place upgrade."""

from __future__ import annotations

import sys

from inferyard.application.types import CommandResult
from inferyard.provisioning.preparation_io import PreparationError


def execute(request) -> tuple[int, CommandResult]:
    from inferyard.provisioning.managed_venv import prepare_managed_venv

    try:
        details = prepare_managed_venv(
            request.out,
            family=request.family or "",
            packages=getattr(request, "venv_packages", None) or (),
            wheel_urls=getattr(request, "venv_wheel_urls", None) or (),
            python=getattr(request, "venv_python", None),
            version=getattr(request, "engine_version", None),
            release_id=getattr(request, "engine_release_id", None),
            build_id=getattr(request, "engine_build_id", None),
            proxy_origin=getattr(request, "proxy_origin", None),
            progress_stream=getattr(request, "progress_stream", False),
            upgrade=getattr(request, "upgrade_venv", False),
        )
    except PreparationError as exc:
        cause = exc.details.get("failure_cause") if isinstance(exc.details, dict) else None
        suffix = f" ({cause})" if cause else ""
        print(f"engine venv preparation failed: {exc.reason}{suffix}", file=sys.stderr)
        status = "interrupted" if exc.code == 130 else "blocked" if exc.code == 2 else "error"
        return exc.code, CommandResult(
            request.command,
            status,
            limitations=(exc.reason,),
            details=exc.details if exc.details is not None else None,
        )
    except OSError:
        print("engine venv preparation failed: io_error", file=sys.stderr)
        return 4, CommandResult(request.command, "error", limitations=("io_error",))
    return 0, CommandResult(request.command, "prepared", "complete", details=details)
