"""Node-local configuration for model scan directories."""

import json
from pathlib import Path

from inferyard.node.credentials import _write_private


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
        return {"primary_root": str(self.primary), "extra_roots": [str(path) for path in extra]}


def merge_managed_engine_installations(scan: dict, engine_roots: list[Path]) -> dict:
    """Include managed installation.json engines (e.g. mlx-lm, vLLM) in asset-scan.v1."""
    import os
    import stat

    engines = list(scan.get("engines") or [])
    seen_paths = {item["path"] for item in engines if isinstance(item, dict) and item.get("path")}
    covered_dirs: set[Path] = set()
    for item in engines:
        raw = item.get("path") if isinstance(item, dict) else None
        if isinstance(raw, str) and raw:
            p = Path(raw)
            covered_dirs.update((p.parent, p.parent.parent))

    for root in engine_roots:
        try:
            root_real = root.resolve(strict=True)
        except OSError:
            continue
        if not root_real.is_dir():
            continue
        for child in sorted(root_real.iterdir(), key=lambda entry: entry.name):
            try:
                if child.is_symlink() or not child.is_dir():
                    continue
                inst = child / "installation.json"
                lstat = inst.lstat()
                if not stat.S_ISREG(lstat.st_mode):
                    continue
                resolved = inst.resolve(strict=True)
                if not resolved.is_relative_to(root_real):
                    continue
                if child.resolve() in covered_dirs:
                    continue
                meta = json.loads(resolved.read_text(encoding="utf-8"))
                if not isinstance(meta, dict) or not isinstance(meta.get("family"), str):
                    continue
                exe = meta.get("executable")
                if not isinstance(exe, str) or not exe.strip():
                    continue
                exe_path = Path(exe)
                if not exe_path.is_absolute() or ".." in exe_path.parts:
                    continue
                child_real = child.resolve(strict=True)
                exe_parent = exe_path.parent.resolve(strict=True)
                if not exe_parent.is_relative_to(child_real):
                    continue
                exe_resolved = exe_path.resolve(strict=True)
                if not exe_resolved.is_file():
                    continue
                if os.name != "nt" and (exe_resolved.stat().st_mode & 0o111) == 0:
                    continue
            except (OSError, ValueError, RuntimeError):
                continue
            inst_text = str(resolved)
            if inst_text not in seen_paths:
                seen_paths.add(inst_text)
                engines.append(
                    {
                        "path": inst_text,
                        "receipt": inst_text,
                        "modified_ns": int(lstat.st_mtime_ns),
                    }
                )
    engines.sort(key=lambda item: (-item["modified_ns"], item["path"]))
    scan["engines"] = engines
    return scan
