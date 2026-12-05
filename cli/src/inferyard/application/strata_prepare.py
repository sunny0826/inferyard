"""Application handler for managed Strata Terminal preparation."""

from __future__ import annotations

import sys

from inferyard.application.types import CommandResult
from inferyard.provisioning.preparation_io import PreparationError


def execute(request):
    from inferyard.provisioning.strata_terminal import prepare_strata

    try:
        details = prepare_strata(
            request.out,
            data_dir=getattr(request, "data_dir", None),
            terminal=getattr(request, "engine_source_url", None),
            expected_sha256=getattr(request, "expected_sha256", None),
            feed=getattr(request, "strata_feed", None),
            release_version=getattr(request, "strata_release_version", None),
            proxy_origin=getattr(request, "proxy_origin", None),
            resume=getattr(request, "resume_transfer", False),
            progress_stream=getattr(request, "progress_stream", False),
            timeout_seconds=request.engine_timeout_seconds,
            engine=not getattr(request, "strata_skip_engine", False),
        )
    except PreparationError as exc:
        cause = exc.details.get("failure_cause") if isinstance(exc.details, dict) else None
        suffix = f" ({cause})" if cause and cause != exc.reason else ""
        print(f"Strata preparation failed: {exc.reason}{suffix}", file=sys.stderr)
        status = "interrupted" if exc.code == 130 else "blocked" if exc.code == 2 else "error"
        return exc.code, CommandResult(
            request.command,
            status,
            limitations=(exc.reason,),
            details=exc.details if exc.details is not None else None,
        )
    return 0, CommandResult(request.command, "prepared", "complete", details=details)
