"""Read-only local asset scanning command execution with sanitized OS error mapping."""

from pathlib import Path
import sys

from inferyard.application.types import CommandResult


def execute(request):
    """Scan declared model and engine roots without starting processes or sending requests."""
    from inferyard.platforms.asset_scan import scan_assets
    from inferyard.platforms.engine_scan_installations import merge_managed_engine_installations

    models_roots = getattr(request, "models_roots", None) or ()
    engine_roots = [Path(root) for root in (getattr(request, "engine_roots", None) or ())]
    include_meta = bool(getattr(request, "include_engine_meta", False))
    deletable_roots = engine_roots if include_meta else None
    try:
        result = scan_assets(
            models_roots,
            engine_roots,
            include_engine_meta=include_meta,
            deletable_roots=deletable_roots,
        )
        result = merge_managed_engine_installations(
            result,
            engine_roots,
            include_engine_meta=include_meta,
            deletable_roots=deletable_roots,
        )
    except OSError:
        print("asset scan failed: io_error", file=sys.stderr)
        return 4, CommandResult(request.command, "error", limitations=("io_error",))
    return 0, CommandResult(request.command, "scanned", "complete", details=result)
