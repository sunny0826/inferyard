"""Node-local configuration for model scan directories."""

import json
from pathlib import Path

from inferyard.node.credentials import _write_private
from inferyard.platforms.engine_scan_installations import merge_managed_engine_installations

__all__ = ["ModelRoots", "merge_managed_engine_installations"]


def _absolute_path(raw: str) -> Path:
    if not isinstance(raw, str) or not raw.strip() or "\x00" in raw:
        raise ValueError("model root must be a non-empty absolute path")
    path = Path(raw)
    if not path.is_absolute():
        raise ValueError("model root must be a non-empty absolute path")
    return path.resolve()


class ModelRoots:
    def __init__(self, state_dir: Path, workspace: Path) -> None:
        self.primary = (workspace / "models").absolute()
        self.config = state_dir / "model_roots.json"

    def _normalize(self, paths: list[str], *, require_directory: bool) -> list[Path]:
        if not isinstance(paths, list):
            raise ValueError("extra_roots must be a list")
        primary = self.primary.resolve()
        result = []
        for raw in paths:
            path = _absolute_path(raw)
            if require_directory and not path.is_dir():
                raise ValueError("model root must be an existing directory")
            if path != primary:
                result.append(path)
        return list(dict.fromkeys(result))

    def paths(self) -> list[Path]:
        try:
            config = self.config.read_text(encoding="utf-8")
        except FileNotFoundError:
            return [self.primary]
        return [self.primary, *self._normalize(json.loads(config), require_directory=False)]

    def get(self) -> dict:
        return self._response(self.paths()[1:])

    def set(self, params: dict) -> dict:
        action = params.get("action")
        if action == "set":
            extra = self._normalize(params.get("extra_roots"), require_directory=True)
        elif action == "add":
            added = self._normalize([params.get("path")], require_directory=True)
            extra = list(dict.fromkeys([*self.paths()[1:], *added]))
        elif action == "remove":
            target = _absolute_path(params.get("path"))
            extra = [path for path in self.paths()[1:] if path != target]
        else:
            raise ValueError("action must be add, remove, or set")
        response = self._response(extra)
        _write_private(self.config, (json.dumps(response["extra_roots"]) + "\n").encode())
        return response

    def _response(self, extra: list[Path]) -> dict:
        return {
            "primary_root": str(self.primary),
            "extra_roots": [str(path) for path in extra],
            "workspace_root": str(self.primary.parent),
        }
