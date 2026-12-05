"""Application handler for independent PolyStrata model (PolyStrata Pack) acquisition."""

from __future__ import annotations

import sys

from inferyard.application.types import CommandResult
from inferyard.provisioning.preparation_io import PreparationError


def execute(request):
    from inferyard.provisioning.polystrata_model_acquire import acquire_polystrata_model

    try:
        details = acquire_polystrata_model(
            request.installation,
            family=getattr(request, "family", None) or "",
            model=getattr(request, "polystrata_model", None) or "",
            data_dir=getattr(request, "data_dir", None),
            context=getattr(request, "context_size", None),
            backend=getattr(request, "polystrata_backend", None),
            model_source=getattr(request, "polystrata_model_source", None),
            gguf_path=getattr(request, "gguf_path", None),
            proxy_origin=getattr(request, "proxy_origin", None),
            progress_stream=getattr(request, "progress_stream", False),
            timeout_seconds=request.model_timeout_seconds,
        )
    except PreparationError as exc:
        cause = exc.details.get("failure_cause") if isinstance(exc.details, dict) else None
        suffix = f" ({cause})" if cause and cause != exc.reason else ""
        print(f"PolyStrata model acquisition failed: {exc.reason}{suffix}", file=sys.stderr)
        status = "interrupted" if exc.code == 130 else "blocked" if exc.code == 2 else "error"
        return exc.code, CommandResult(
            request.command,
            status,
            limitations=(exc.reason,),
            details=exc.details if exc.details is not None else None,
        )
    return 0, CommandResult(request.command, "acquired", "complete", details=details)
