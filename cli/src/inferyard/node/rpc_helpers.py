"""Workspace cleanup, asset deletion, and scan metadata helpers for NodeRPC."""

from __future__ import annotations

import os
import shutil
from contextlib import suppress
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.node._common import SAFE_ID_CHARS, check_no_symlink_ancestors
from inferyard.node.engine_ops import (
    delete_managed_engine_dir,
    is_engine_dir_in_use,
    managed_delete_unit,
)
from inferyard.node.workspace_root import MANAGED_SUBDIRS, default_workspace, owning_workspace

if TYPE_CHECKING:
    from collections.abc import Mapping

    from inferyard.contracts.json_digest import JSONRecord, JSONValue
    from inferyard.node.job_runner import JobRunner
    from inferyard.node.service_supervisor import ServiceSupervisor


def check_cleanup_tree(path: Path) -> None:
    if path.is_symlink():
        raise ValueError("workspace_cleanup_symlink_refused")
    if not path.exists() or not path.is_dir():
        return
    for root, directories, files in os.walk(path, followlinks=False):
        if any((Path(root) / name).is_symlink() for name in (*directories, *files)):
            raise ValueError("workspace_cleanup_symlink_refused")


def remove_managed(path: Path) -> str | None:
    if not path.exists() and not path.is_symlink():
        return None
    shutil.rmtree(path) if path.is_dir() and not path.is_symlink() else path.unlink()
    return str(path)


def _require_target_path(raw: JSONValue) -> Path:
    if not isinstance(raw, str) or not raw.strip() or "\x00" in raw:
        raise ValueError("asset_delete_not_found")
    return Path(raw)


def _annotate_asset_item(item: JSONValue, *, bucket: str, workspaces: list[Path]) -> None:
    if not isinstance(item, dict):
        return
    raw_path = item.get("path")
    if not isinstance(raw_path, str) or not raw_path.strip():
        return
    target = Path(raw_path)
    try:
        resolved = target.resolve()
    except OSError:
        resolved = target
    owner = owning_workspace(resolved, workspaces)
    if bucket == "models":
        item["deletable"] = owner is not None
    if owner is not None and (unit := managed_delete_unit(resolved, owner)) != resolved:
        item["delete_path"] = str(unit)


def annotate_scanned_assets(merged: JSONRecord, workspaces: list[Path]) -> None:
    resolved_workspaces = [ws.resolve() for ws in workspaces]
    for bucket in ("models", "engines"):
        entries = merged.get(bucket)
        if not isinstance(entries, (list, tuple)):
            continue
        for item in entries:
            _annotate_asset_item(item, bucket=bucket, workspaces=resolved_workspaces)


def delete_node_asset(
    params: JSONRecord,
    *,
    state_dir: Path,
    workspaces: list[Path],
    supervisor: ServiceSupervisor | None,
) -> JSONRecord:
    from inferyard.node.rpc import RPCError
    from inferyard.platforms.asset_cleanup import delete_asset_safely

    if "kind" in params and params["kind"] not in ("model", "engine"):
        raise ValueError("kind must be model or engine")
    target = _require_target_path(params["target"])
    workspace = owning_workspace(target, workspaces)
    if workspace is None or ".." in target.parts:
        raise ValueError("asset_delete_outside_allowed_roots")
    check_no_symlink_ancestors(target, workspace, "asset_delete_symlink_refused")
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


def _collect_finished_job_targets(state_dir: Path, jobs: JobRunner | None) -> list[Path]:
    targets: list[Path] = []
    records = jobs.list() if jobs is not None else ()
    for record in records:
        state = record.get("state") or record.get("status")
        job_id = record.get("job_id") or record.get("task_id")
        if state in ("running", "starting") or not isinstance(job_id, str):
            continue
        if not job_id or set(job_id) - SAFE_ID_CHARS:
            raise ValueError("invalid job_id")
        targets.append(state_dir / "jobs" / job_id / "results")
    return targets


def _collect_workspace_cleanup_targets(state_dir: Path) -> list[Path]:
    targets: list[Path] = []
    reports = state_dir / "reports"
    check_cleanup_tree(reports)
    if reports.is_dir():
        targets.extend(reports.glob("export-*"))
    for name in ("candidates", "bound", "results", "reports"):
        root = default_workspace(state_dir) / name
        check_cleanup_tree(root)
        if root.exists() and not root.is_dir():
            raise ValueError("workspace_cleanup_invalid_root")
        if root.is_dir():
            targets.extend(root.iterdir())
    return targets


def managed_clean(state_dir: Path, jobs: JobRunner | None) -> JSONRecord:
    targets = [
        *_collect_finished_job_targets(state_dir, jobs),
        *_collect_workspace_cleanup_targets(state_dir),
    ]
    unique = list(dict.fromkeys(targets))
    for target in unique:
        check_cleanup_tree(target)
    return {"removed": [val for target in unique if (val := remove_managed(target)) is not None]}


def clean_workspace_target(
    params: JSONRecord,
    *,
    state_dir: Path,
    workspace: Path,
    workspaces: list[Path],
    supervisor: ServiceSupervisor | None,
) -> Mapping[str, JSONValue]:
    from inferyard.node.rpc import RPCError
    from inferyard.platforms.asset_cleanup import delete_asset_safely

    target = _require_target_path(params["target"]).absolute()
    check_targets = [target]
    owner = owning_workspace(target, workspaces)
    if owner is not None and ".." not in target.parts:
        with suppress(OSError, ValueError):
            check_no_symlink_ancestors(target, owner, "asset_delete_symlink_refused")
            if (unit := managed_delete_unit(target, owner)) != target:
                check_targets.append(unit)
    in_use = any(
        not cand.is_symlink() and cand.exists() and is_engine_dir_in_use(cand, supervisor)
        for cand in check_targets
    )
    if in_use:
        raise RPCError("service_active", "asset is in use by an active service")
    return delete_asset_safely(
        target,
        allowed_roots=[workspace / name for name in MANAGED_SUBDIRS],
        protected_roots=[state_dir / "jobs", state_dir / "services"],
    )
