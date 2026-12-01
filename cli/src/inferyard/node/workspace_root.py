"""Node-local download workspace location (engines/ and models/ live underneath)."""

from __future__ import annotations

import json
import os
import tempfile
from pathlib import Path

from inferyard.node.credentials import _write_private
from inferyard.provisioning.preparation_io import linked

CONFIG_NAME = "workspace.json"
MANAGED_SUBDIRS = ("engines", "models")


def default_workspace(state_dir: Path) -> Path:
    return (state_dir / "workspace").absolute()


def _read(state_dir: Path) -> dict:
    try:
        data = json.loads((state_dir / CONFIG_NAME).read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {}
    return data if isinstance(data, dict) else {}


def _valid(raw) -> Path | None:
    if not isinstance(raw, str) or not raw.strip() or "\x00" in raw:
        return None
    path = Path(raw)
    return path if path.is_absolute() else None


def load_workspaces(state_dir: Path) -> tuple[Path, list[Path]]:
    """Return the active workspace and previously used workspaces that still exist."""
    data = _read(state_dir)
    current = _valid(data.get("path")) or default_workspace(state_dir)
    previous = _history(data, current)
    return current, [path for path in previous if path.is_dir()]


def _history(data: dict, current: Path) -> list[Path]:
    paths = [_valid(raw) for raw in data.get("previous") or ()]
    return list(dict.fromkeys(p for p in paths if p is not None and p != current))


def prepare_workspace(raw) -> Path:
    path = _valid(raw)
    if path is None:
        raise ValueError("workspace must be a non-empty absolute path")
    path = Path(os.path.abspath(path))
    if os.path.lexists(path) and linked(path):
        raise ValueError("workspace cannot be a symlink")
    if path.exists() and not path.is_dir():
        raise ValueError("workspace must be a directory")
    for name in MANAGED_SUBDIRS:
        sub = path / name
        if os.path.lexists(sub) and linked(sub):
            raise ValueError("workspace cannot contain symlinked engines/ or models/")
        sub.mkdir(parents=True, exist_ok=True)
        with tempfile.NamedTemporaryFile(dir=sub, prefix=".inferyard-write-probe-"):
            pass
    return path


def save_workspace(state_dir: Path, raw) -> tuple[Path, list[Path]]:
    """Persist a new active workspace and remember the previous ones."""
    new = prepare_workspace(raw)
    data = _read(state_dir)
    current = _valid(data.get("path")) or default_workspace(state_dir)
    # Offline (e.g. unplugged) directories stay in history so their assets return later.
    history = [path for path in (current, *_history(data, current)) if path != new]
    payload = {"path": str(new), "previous": [str(path) for path in dict.fromkeys(history)]}
    _write_private(state_dir / CONFIG_NAME, (json.dumps(payload, indent=2) + "\n").encode())
    return load_workspaces(state_dir)


def owning_workspace(target: Path, workspaces: list[Path]) -> Path | None:
    """Return the workspace whose managed engines/ or models/ tree contains target."""
    for workspace in workspaces:
        for candidate in (workspace, workspace.resolve()):
            if any(
                target.is_relative_to(candidate / name) and target != candidate / name
                for name in MANAGED_SUBDIRS
            ):
                return candidate
    return None


def replace_target_workspace(raw, workspaces: list[Path]) -> Path:
    """Workspace that owns an engine being replaced; defaults to the active one."""
    path = _valid(raw)
    return (owning_workspace(path, workspaces) if path else None) or workspaces[0]
