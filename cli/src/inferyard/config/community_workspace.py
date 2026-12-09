"""Export a reviewed corpus, workspace defaults, and local model/engine asset hashing."""

from __future__ import annotations

from collections.abc import Iterable
from dataclasses import replace
import errno
import os
import stat
from pathlib import Path
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from inferyard.application.types import CommandRequest
    from inferyard.contracts.json_digest import JSONRecord

from inferyard.bundles.registry import (
    bundle_bytes, bundle_names, default_bundles, resolve_bundle_spec, workspace_bundles,
)
from inferyard.config.bundle import require_review
from inferyard.errors import ContractError
from inferyard.platforms.gguf_metadata import read_metadata
from inferyard.platforms.output_tree import anchored
from inferyard.provisioning.preparation_io import (
    NewDirectory, PreparationError, atomic_write_bytes, base_details, file_record, finish,
    json_bytes, linked, new_path, read_json, require_platform, sha256, stat_record,
)
from inferyard.provisioning.runtime_profiles import resource_bytes

_MANAGED_WORKSPACE_SUBDIRS = frozenset({"models", "engines", "results", "reports"})
_READONLY_ERRNOS = frozenset({errno.EACCES, errno.EPERM, errno.EROFS})
_LEGACY_BUILTIN_BUNDLE_SHA256: dict[str, frozenset[str]] = {
    "zh-core": frozenset({
        "5296dd8c59613e1142a0e9ec887509ab8d7266f49f88a614d343188640fc15c6",
        "3c1b80d11ec17512b45209c2ba4220916135ae6c0730f04df41466f8412da74a",
        "104be7ab2aa40a5090b6b631e6a8f3ef8f210e4f3d46b2cb3daa1a70a5170759",
    }),
    "zh-svg-pelican": frozenset({
        "c49994a632a23a33f90ccae71e7ebb5c65b54831f9c36d586ccacd49dac105b3",
    }),
    "zh-smoke": frozenset({
        "cf7dcb52e7383791d37253e2b4df5245c8c87f91ebc5d3836e21c4d8c4790494",
        "ef0ca1c373066e7f5582f03dd8b2074473c2df0ec2a50293db929a42baf2bfb9",
        "116bd34a42c6f4f2ef52b38fbe855915d0d88d891487888dec686ecddc9a3375",
    }),
    "zh-context-speed": frozenset({
        "5c8206b671c7896ff8f39e248b4e99f06131447e6a00887f9e25c17cc91a0311",
    }),
}


def _is_regular_dir(path: Path) -> bool:
    return os.path.lexists(path) and not linked(path) and path.is_dir()


def _is_regular_file(path: Path) -> bool:
    return os.path.lexists(path) and not linked(path) and path.is_file()


def _recorded_bundle_sha(prep: JSONRecord, item: JSONRecord, name: str) -> str | None:
    recorded = item.get("bundle_sha256")
    if isinstance(recorded, str):
        return recorded
    if prep.get("bundle") == name and isinstance(top := prep.get("bundle_sha256"), str):
        return top
    return None


def _load_syncable_workspace(workspace: Path) -> tuple[Path, Path, JSONRecord] | None:
    try:
        ws = Path(workspace).resolve(strict=True)
        prep_path, bundles_dir = ws / "preparation.json", ws / "bundles"
        if not (ws.is_dir() and _is_regular_file(prep_path) and _is_regular_dir(bundles_dir)):
            return None
        prep = read_json(prep_path)
    except (OSError, PreparationError):
        return None
    valid = (
        type(prep) is dict
        and prep.get("kind") == "community_init.v1"
        and type(prep.get("bundles")) is list
    )
    return (prep_path, bundles_dir, prep) if valid else None


def _update_prep_sha(prep: JSONRecord, item: JSONRecord, name: str, expected_sha: str) -> bool:
    dirty = False
    if item.get("bundle_sha256") != expected_sha:
        item["bundle_sha256"] = expected_sha
        dirty = True
    if prep.get("bundle") == name and prep.get("bundle_sha256") != expected_sha:
        prep["bundle_sha256"] = expected_sha
        dirty = True
    return dirty


def _is_managed_builtin_copy(
    prep: JSONRecord, item: JSONRecord, name: str, current_sha: str
) -> bool:
    if current_sha != _recorded_bundle_sha(prep, item, name):
        return False
    source = item.get("bundle_source")
    if source == "builtin":
        return True
    if source is not None:
        return False
    return current_sha in _LEGACY_BUILTIN_BUNDLE_SHA256.get(name, frozenset())


def _sync_bundle_entry(
    prep: JSONRecord, item: JSONRecord, bundles_dir: Path, name: str
) -> tuple[bool, bool]:
    target = bundles_dir / f"{name}.json"
    if not _is_regular_file(target):
        return False, False
    expected_raw = bundle_bytes(name)
    expected_sha = sha256(expected_raw)
    current_sha = sha256(target.read_bytes())
    if current_sha == expected_sha:
        return False, _update_prep_sha(prep, item, name, expected_sha)
    if not _is_managed_builtin_copy(prep, item, name, current_sha):
        return False, False
    atomic_write_bytes(target, expected_raw, prefix=f".{target.name}.")
    item["bundle_source"] = "builtin"
    _update_prep_sha(prep, item, name, expected_sha)
    return True, True


def _iter_managed_entries(
    prep: JSONRecord, known: set[str], selected: set[str] | None
) -> Iterable[tuple[JSONRecord, str]]:
    for item in prep["bundles"]:
        name = item.get("bundle") if type(item) is dict else None
        if type(name) is str and name in known and (selected is None or name in selected):
            yield item, name


def pending_workspace_bundle_bytes(workspace: Path, name: str) -> bytes | None:
    """Return newer packaged bytes if <workspace>/bundles/<name>.json will auto-sync on prepare."""
    loaded = _load_syncable_workspace(workspace)
    if loaded is None or name not in set(bundle_names()):
        return None
    _, bundles_dir, prep = loaded
    for item, entry_name in _iter_managed_entries(prep, {name}, {name}):
        target = bundles_dir / f"{entry_name}.json"
        if not _is_regular_file(target):
            return None
        expected_raw = bundle_bytes(entry_name)
        current_sha = sha256(target.read_bytes())
        if current_sha != sha256(expected_raw) and _is_managed_builtin_copy(
            prep, item, entry_name, current_sha
        ):
            return expected_raw
    return None


def sync_workspace_bundles(workspace: Path, *, names: Iterable[str] | None = None) -> bool:
    """Refresh unmodified managed built-in bundles in an initialized workspace."""
    loaded = _load_syncable_workspace(workspace)
    if loaded is None:
        return False
    prep_path, bundles_dir, prep = loaded
    known, selected = set(bundle_names()), (set(names) if names is not None else None)
    updated_bundle = prep_dirty = False
    try:
        for item, name in _iter_managed_entries(prep, known, selected):
            refreshed, dirty = _sync_bundle_entry(prep, item, bundles_dir, name)
            updated_bundle |= refreshed
            prep_dirty |= dirty
        if prep_dirty:
            atomic_write_bytes(prep_path, json_bytes(prep), prefix=".preparation.json.")
    except OSError as exc:
        if isinstance(exc, PermissionError) or exc.errno in _READONLY_ERRNOS:
            return False
        raise
    return updated_bundle or prep_dirty


def sync_workspace_bundle_path(bundle_path: Path) -> bool:
    """Refresh a workspace built-in bundle addressed via <workspace>/bundles/<name>.json."""
    try:
        candidate = Path(os.path.normpath(Path(bundle_path).absolute()))
        if candidate.suffix != ".json" or candidate.parent.name != "bundles":
            return False
        if not (_is_regular_file(candidate) and _is_regular_dir(candidate.parent)):
            return False
        ws = candidate.parent.parent.resolve(strict=True)
        if not (ws.is_dir() and _is_regular_file(ws / "preparation.json")):
            return False
    except OSError:
        return False
    return sync_workspace_bundles(ws, names=(candidate.stem,))


def latest(paths):
    return max(paths, key=lambda p: (p.stat().st_mtime_ns, str(p)), default=None)


def preflight_files(workspace):
    root = workspace / "preflight"
    if not root.exists():
        return []
    if not root.is_dir():
        raise PreparationError("workspace_artifact_unreadable")
    direct = root / "device-preflight.json"
    return [*([direct] if direct.exists() else []), *sorted(root.glob("*/device-preflight.json"))]


def latest_preflight(workspace):
    return latest(preflight_files(workspace))


def _workspace_bundle_path(workspace: Path, bundle: Path | None) -> Path | None:
    if bundle is not None and not bundle.is_absolute() and bundle.parent == Path(".") and not bundle.suffix:
        return workspace / "bundles" / (bundle.name + ".json")
    return bundle


def resolve_candidate_inputs(request: CommandRequest) -> CommandRequest:
    if request.workspace is None:
        if request.preflight is None or request.output_root is None:
            raise PreparationError("invalid_input")
        return request
    try:
        workspace = request.workspace.resolve(strict=True)
        if not workspace.is_dir():
            raise PreparationError("invalid_workspace")
        sync_workspace_bundles(workspace)
        bundle = _workspace_bundle_path(workspace, request.bundle_path)
        preflight = request.preflight or latest_preflight(workspace)
        if preflight is None:
            raise PreparationError("device_preflight_missing")
        read_json(preflight)
        read_json(bundle)
        return replace(request, preflight=preflight, bundle_path=bundle, output_root=request.output_root or workspace / "results")
    except OSError, TypeError:
        raise PreparationError("workspace_artifact_unreadable") from None


def model_template(model):
    try:
        metadata = read_metadata(model)
    except ValueError, UnicodeError:
        raise PreparationError("invalid_input") from None
    template = metadata.get("tokenizer.chat_template") or metadata.get("tokenizer.chat_template.default")
    if not isinstance(template, str) or not template.strip():
        raise PreparationError("model_chat_template_required")
    try:
        return metadata, template.encode("utf-8")
    except UnicodeError:
        raise PreparationError("model_chat_template_required") from None


def libraries(engine, patterns):
    engine = Path(engine).resolve(strict=True)
    result, names = {engine.name: file_record(engine)["sha256"]}, {engine.name.casefold()}
    for path in sorted({p for pattern in patterns for p in engine.parent.glob(pattern)}):
        try:
            resolved = path.resolve(strict=True)
            regular = stat.S_ISREG(resolved.stat().st_mode)
        except OSError as exc:
            if isinstance(exc, FileNotFoundError) or exc.errno == errno.ELOOP:
                raise PreparationError("invalid_library_manifest") from None
            raise
        if not resolved.is_relative_to(engine.parent) or not regular or path.name.casefold() in names:
            raise PreparationError("invalid_library_manifest")
        names.add(path.name.casefold())
        result[path.name] = file_record(path)["sha256"]
    return result


def prepare_assets(request):
    require_platform(("Linux", "x64"))
    new_path(request.out, (request.model_path, request.engine_path))
    model, engine = stat_record(request.model_path), file_record(request.engine_path)
    _, template = model_template(model["path"])
    manifest = libraries(engine["path"], ("*.so", "*.so.*"))
    output = NewDirectory(request.out, (request.model_path, request.engine_path))
    template_record = file_record(output.write("chat-template.jinja", template))
    if template_record["sha256"] != sha256(template):
        raise PreparationError("serialization_mismatch", 4)
    output.json("engine-sha256.json", manifest)
    details = {
        **base_details(output.path), "model": model, "engine": engine, "template": template_record,
        "runtime_library_manifest": str(output.path / "engine-sha256.json"),
        "libraries": manifest, "assets": str(output.path / "assets.json"),
    }
    return finish(output, "assets.json", "config_assets.v1", details)


def _prepare_workspace_output(raw_out):
    out = Path(raw_out).absolute()
    if not os.path.lexists(out):
        return NewDirectory(out)
    if linked(out) or not stat.S_ISDIR(out.lstat().st_mode):
        raise PreparationError("output_exists")
    for entry in os.scandir(out):
        if entry.name not in _MANAGED_WORKSPACE_SUBDIRS or linked(Path(entry.path)) or not entry.is_dir(follow_symlinks=False):
            raise PreparationError("output_exists")
    parent = out.parent.resolve(strict=True)
    if not parent.is_dir():
        raise NotADirectoryError(parent)
    resolved = parent / out.name
    output = NewDirectory.__new__(NewDirectory)
    output.path = resolved
    with NewDirectory.errors(), anchored(resolved, create=False) as (tree, handle):
        output.identity = tree.identity(handle)
    return output


def _load_bundles(specs: Iterable[str]) -> dict[str, tuple[bytes, str]]:
    known = set(bundle_names())
    bundles: dict[str, tuple[bytes, str]] = {}
    for spec in specs:
        source = "builtin" if spec in known else "local"
        name, raw, doc = resolve_bundle_spec(spec)
        if name in bundles:
            raise PreparationError("invalid_input")
        try:
            require_review(doc)
        except ContractError as error:
            if error.path == "bundle.review_records" and error.reason == "human_corpus_review_required":
                raise PreparationError("human_corpus_review_required", 4) from None
            raise PreparationError("package_resource_invalid", 4) from None
        except ValueError:
            raise PreparationError("package_resource_invalid", 4) from None
        bundles[name] = (raw, source)
    return bundles


def _select_init_bundles(request: CommandRequest) -> tuple[tuple[str, ...], bool]:
    multi, single = getattr(request, "community_bundles", None), getattr(request, "community_bundle", None)
    if multi:
        return tuple(multi), True
    if single:
        return (single,), True
    return workspace_bundles(), False


def _default_scope(names: list[str], explicit: bool) -> list[str]:
    if explicit:
        return names
    defaults = default_bundles()
    return [name for name in names if name in defaults] or names


def initialize(request: CommandRequest) -> JSONRecord:
    require_platform(("Linux", "x64"), ("Windows", "x64"), ("Darwin", "arm64"))
    specs, explicit = _select_init_bundles(request)
    bundles = _load_bundles(specs)
    templates = {p: resource_bytes(f"configs/{p}.example.toml") for p in ("linux", "macos", "windows")}
    output = _prepare_workspace_output(request.out)
    output.write("README.md", resource_bytes("README.md").decode().replace("{{WORKSPACE}}", str(output.path)).encode())
    for name, (raw, _) in bundles.items():
        output.write(f"bundles/{name}.json", raw)
    for system, raw in templates.items():
        output.write(f"configs/{system}.example.toml", raw)
    for name in ("assets", "results", "preflight", "candidates", "bound", "reports"):
        output.directory(name)
    selected = next(iter(bundles))
    required = _default_scope(list(bundles), explicit)
    details = {
        **base_details(output.path),
        "bundles": [
            {
                "bundle": name,
                "bundle_path": str(output.path / f"bundles/{name}.json"),
                "bundle_sha256": sha256(raw),
                "bundle_source": source,
            }
            for name, (raw, source) in bundles.items()
        ],
        "default_bundles": required,
        "bundle": selected,
        "bundle_path": str(output.path / f"bundles/{selected}.json"),
        "bundle_sha256": sha256(bundles[selected][0]),
        "readme": str(output.path / "README.md"),
        "configs": {p: str(output.path / f"configs/{p}.example.toml") for p in templates},
        "preparation": str(output.path / "preparation.json"),
    }
    return finish(output, "preparation.json", "community_init.v1", details)
