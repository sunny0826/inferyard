"""Dispatch installed preparation actions and map their fixed failure reasons."""

import sys

from inferyard.application.types import CommandResult
from inferyard.provisioning.preparation_io import PreparationError


def execute(request):
    try:
        if request.command == "init":
            from inferyard.config.community_workspace import initialize

            details = initialize(request)
        elif request.command == "runtime prepare":
            from inferyard.provisioning.windows_runtime_prepare import prepare

            details = prepare(request)
        elif request.command == "config assets":
            from inferyard.config.community_assets import prepare

            details = prepare(request)
        elif request.command == "config describe":
            from inferyard.config.local_engines.inspection import describe

            details = describe(request)
        elif request.command == "config create" and (
            request.installation is not None
            or (
                request.model_path is not None
                and request.benchmark_profile is None
                and request.preflight is None
                and getattr(request, "workspace", None) is None
            )
        ):
            from inferyard.config.local_engines.candidate import create

            details = create(request)
        elif request.command == "config create":
            if request.prompt_cache is not None:
                raise PreparationError("local_engine_installation_required")
            from inferyard.config.community_candidates import create

            details = create(request)
        else:
            from inferyard.config.service_binding import prepare

            details = prepare(request)
    except PreparationError as exc:
        print(f"preparation failed: {exc.reason}", file=sys.stderr)
        return exc.code, CommandResult(
            request.command,
            "blocked" if exc.code == 2 else "error",
            limitations=(exc.reason,),
            details=exc.details if exc.details is not None else None,
        )
    return 0, CommandResult(request.command, "prepared", "complete", details=details)
