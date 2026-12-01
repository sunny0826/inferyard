"""Safe deletion of downloaded engines/models inside known node workspaces."""

from __future__ import annotations

import os
from pathlib import Path

from inferyard.node.engine_ops import (
    delete_managed_engine_dir,
    is_engine_dir_in_use,
    managed_delete_unit,
)
from inferyard.node.workspace_root import MANAGED_SUBDIRS, owning_workspace


def delete_node_asset(params: dict, workspaces: list[Path], *, state_dir: Path, supervisor) -> dict:
    from inferyard.node.rpc import RPCError
    from inferyard.platforms.asset_cleanup import delete_asset_safely
    from inferyard.provisioning.preparation_io import linked

    if "kind" in params and params["kind"] not in ("model", "engine"):
        raise ValueError("kind must be model or engine")
    raw = params["target"]
    if not isinstance(raw, str) or not raw.strip() or "\x00" in raw:
        raise ValueError("asset_delete_not_found")
    target = Path(raw)
    workspace = owning_workspace(target, workspaces)
    if workspace is None or ".." in target.parts:
        raise ValueError("asset_delete_outside_allowed_roots")
    if linked(workspace):
        raise ValueError("asset_delete_symlink_refused")
    for parent in target.parents:
        if not parent.is_relative_to(workspace):
            break
        if os.path.lexists(parent) and linked(parent):
            raise ValueError("asset_delete_symlink_refused")
    if os.path.lexists(target) and linked(target):
        raise ValueError("asset_delete_symlink_refused")
    target = managed_delete_unit(target, workspace)
    if target.exists() and is_engine_dir_in_use(target, supervisor):
        raise RPCError("service_active", "asset is in use by an active service")
    if (managed_result := delete_managed_engine_dir(target, workspace)) is not None:
        return managed_result
    result = delete_asset_safely(
        target,
        allowed_roots=[workspace / name for name in MANAGED_SUBDIRS],
        protected_roots=[(state_dir / name).absolute() for name in ("jobs", "services")],
    )
    return {"deleted": True, "removed": result["deleted"]}
