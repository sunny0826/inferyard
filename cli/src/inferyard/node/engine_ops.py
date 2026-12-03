"""Managed engine installation, in-place venv upgrade, and safe deletion helpers."""

from __future__ import annotations

import json
import os
import shutil
from dataclasses import dataclass
from pathlib import Path, PureWindowsPath
from typing import Any

import psutil

from inferyard.errors import PreflightError
from inferyard.node.workspace_root import replace_target_workspace
from inferyard.platforms.asset_cleanup import SEALED_EVIDENCE_MARKERS
from inferyard.platforms.identity import process_start_ticks
from inferyard.provisioning.linux_cuda_runtime import normalize_runtime_specs
from inferyard.provisioning.managed_engine_receipt import read_managed_engine_receipt
from inferyard.provisioning.preparation_io import PreparationError, linked


def find_uv() -> str | None:
    exe = "uv.exe" if os.name == "nt" else "uv"
    uv_dir = os.environ.get("INFERYARD_UV_DIR")
    candidates = [
        Path(uv_dir) / exe if uv_dir else None,
        Path.home() / ".local" / "share" / "inferyard" / "bin" / exe,
        Path.home() / ".local" / "bin" / exe,
    ]
    for candidate in candidates:
        if candidate is not None and candidate.is_file() and os.access(candidate, os.X_OK):
            return str(candidate)
    return shutil.which("uv")


def managed_delete_unit(target: Path, workspace: Path) -> Path:
    """Promote a file inside a managed download/install dir to its receipted unit root."""
    models_root = workspace / "models"
    if target.is_relative_to(models_root) and target != models_root:
        parent = target.parent
        if (
            parent != models_root
            and parent.is_relative_to(models_root)
            and (parent / "source.json").is_file()
            and not (parent / "source.json").is_symlink()
        ):
            return parent
    engines_root = workspace / "engines"
    if target.is_relative_to(engines_root) and target != engines_root:
        for candidate in (target, *target.parents):
            if candidate == engines_root or not candidate.is_relative_to(engines_root):
                break
            if candidate.is_dir() and (
                any(
                    (candidate / receipt).is_file() and not (candidate / receipt).is_symlink()
                    for receipt in ("engine-prepare.json", "runtime-receipt.json", "installation.json")
                )
                or read_managed_engine_receipt(candidate) is not None
            ):
                return candidate
    return target


def resolve_managed_engine_unit(raw_path: str, workspace: Path) -> Path | None:
    """Resolve a path inside workspace/engines to its receipted engine directory."""
    if not isinstance(raw_path, str) or not raw_path.strip() or "\x00" in raw_path:
        return None
    target = Path(raw_path)
    ws = workspace.absolute()
    if linked(ws):
        raise ValueError("asset_delete_symlink_refused")
    if not target.is_relative_to(ws):
        ws = ws.resolve()
    if not target.is_relative_to(ws) or ".." in target.parts:
        return None
    for parent in target.parents:
        if not parent.is_relative_to(ws):
            break
        if os.path.lexists(parent) and linked(parent):
            raise ValueError("asset_delete_symlink_refused")
    if os.path.lexists(target) and linked(target):
        raise ValueError("asset_delete_symlink_refused")
    unit = managed_delete_unit(target, ws)
    engines_root = (ws / "engines").resolve()
    try:
        resolved = unit.resolve(strict=True)
    except OSError:
        return None
    if resolved.parent != engines_root or not resolved.is_dir():
        return None
    return resolved


def _infer_family_from_binary_ref(raw: Any) -> str:
    if not isinstance(raw, str) or not raw.strip():
        return ""
    name = PureWindowsPath(raw.strip()).name.lower()
    if name.startswith("llama-server"):
        return "llama-cpp"
    if name.startswith("ninfer-"):
        return "ninfer"
    return ""


def _read_json_dict(path: Path) -> dict[str, Any] | None:
    if not path.is_file() or path.is_symlink():
        return None
    try:
        doc = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return doc if isinstance(doc, dict) else None


def read_managed_engine_family(unit: Path) -> str:
    """Read declared or inferred engine family from a managed engine directory."""
    if (inst_doc := _read_json_dict(unit / "installation.json")) is not None:
        fam = str(inst_doc.get("family") or "").strip()
        if fam:
            return fam
    if (managed_doc := read_managed_engine_receipt(unit)) is not None:
        fam = str(managed_doc.get("family") or "").strip()
        if fam:
            return fam
    for receipt_name in ("runtime-receipt.json", "engine-prepare.json"):
        doc = _read_json_dict(unit / receipt_name)
        if doc is None:
            continue
        fam = str(doc.get("family") or "").strip()
        if fam:
            return fam
        inferred = _infer_family_from_binary_ref(doc.get("engine") or doc.get("engine_binary"))
        if inferred:
            return inferred
    for sub in ("", "engine", "bin"):
        for exe in ("llama-server", "llama-server.exe"):
            cand = (unit / sub / exe) if sub else (unit / exe)
            if cand.is_file() and not cand.is_symlink():
                return "llama-cpp"
    return ""


def validate_managed_venv_target(unit: Path, expected_family: str) -> None:
    """Ensure unit is a non-symlink managed venv directory matching expected_family."""
    if not expected_family:
        raise ValueError("family is required for managed_venv upgrade")
    if not os.path.lexists(unit) or linked(unit) or not unit.is_dir():
        raise ValueError("managed_venv directory is missing or symlinked")
    doc = _read_json_dict(unit / "installation.json")
    if doc is None:
        raise ValueError("managed_venv installation.json not found or invalid")
    declared = str(doc.get("family") or "").strip()
    if not declared or declared != expected_family:
        raise ValueError("managed_venv family mismatch")
    venv_dir = unit / "venv"
    if not venv_dir.is_dir() or venv_dir.is_symlink():
        raise ValueError("managed_venv directory is missing or symlinked")
    unit_real = unit.resolve(strict=True)
    venv_py = venv_dir / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")
    if not venv_py.is_file() or not venv_py.parent.resolve(strict=True).is_relative_to(unit_real):
        raise ValueError("managed_venv python is missing or outside engine directory")


def _path_inside_dir(raw: Any, raw_dir: Path, resolved_dir: Path) -> bool:
    if not isinstance(raw, str) or not raw.strip():
        return False
    path = Path(raw)
    if not path.is_absolute():
        return False
    try:
        abs_path = path.absolute()
        if abs_path == raw_dir or abs_path.is_relative_to(raw_dir):
            return True
        res_path = path.resolve(strict=False)
        return res_path == resolved_dir or res_path.is_relative_to(resolved_dir)
    except OSError:
        return False


def _service_candidate_paths(record: dict) -> tuple[list[str], bool, bool]:
    paths: list[str] = []
    has_engine_path = False
    for key in ("engine_path", "installation", "runtime_receipt", "engine"):
        val = record.get(key)
        if isinstance(val, str) and val.strip() and Path(val).is_absolute():
            paths.append(val)
            has_engine_path = True
    model_val = record.get("model")
    if isinstance(model_val, str) and model_val.strip() and Path(model_val).is_absolute():
        paths.append(model_val)
    log_path = record.get("log_path")
    if isinstance(log_path, str) and log_path.strip():
        plan = _read_json_dict(Path(log_path).parent / "serve-plan.json")
        if plan is not None:
            argv = plan.get("argv")
            if isinstance(argv, list) and argv and isinstance(argv[0], str):
                paths.append(argv[0])
                has_engine_path = True
            wd = plan.get("working_directory")
            if isinstance(wd, str) and wd.strip():
                paths.append(wd)
                has_engine_path = True
    pid, ticks = record.get("pid"), record.get("start_ticks")
    if type(pid) is int and type(ticks) is int:
        try:
            if process_start_ticks(pid) != ticks:
                return paths, has_engine_path, False
            proc = psutil.Process(pid)
            for val in (proc.exe(), proc.cwd(), *(proc.cmdline() or ())):
                if isinstance(val, str) and val.strip() and Path(val).is_absolute():
                    paths.append(val)
                    has_engine_path = True
        except (OSError, PreflightError, psutil.Error):
            pass
    return paths, has_engine_path, True


def is_engine_dir_in_use(target_dir: Path, supervisor: Any) -> bool:
    """Return True if any active/starting/stopping service references a path inside target_dir."""
    if supervisor is None:
        return False
    list_fn = getattr(supervisor, "list", None)
    if not callable(list_fn):
        return False
    try:
        raw_dir = target_dir.absolute()
        resolved_dir = target_dir.resolve(strict=True)
    except OSError:
        return False
    target_family = read_managed_engine_family(resolved_dir)
    for record in list_fn():
        if record.get("status") not in ("starting", "running", "stopping"):
            continue
        paths, has_engine_path, alive = _service_candidate_paths(record)
        if not alive:
            continue
        if any(_path_inside_dir(p, raw_dir, resolved_dir) for p in paths):
            return True
        if not has_engine_path and target_family:
            svc_family = str(record.get("family") or record.get("engine") or "").strip()
            if svc_family == target_family:
                return True
    return False


def delete_managed_engine_dir(target: Path, workspace: Path) -> dict | None:
    """Delete a receipted engine dir while allowing venv or intra-dir shared-lib symlinks."""
    engines_root = (workspace / "engines").resolve()
    try:
        resolved = target.resolve(strict=True)
    except OSError:
        return None
    if resolved.parent != engines_root or not resolved.is_dir():
        return None

    def has_receipt(name: str) -> bool:
        p = resolved / name
        return p.is_file() and not p.is_symlink()

    venv_root = resolved / "venv"
    is_venv = has_receipt("installation.json") and venv_root.is_dir() and not venv_root.is_symlink()
    is_prepared = (
        has_receipt("engine-prepare.json")
        or has_receipt("runtime-receipt.json")
        or read_managed_engine_receipt(resolved) is not None
    )
    if not is_venv and not is_prepared:
        return None
    for root, directories, files in os.walk(resolved, followlinks=False):
        root_path = Path(root)
        in_venv = is_venv and (root_path == venv_root or root_path.is_relative_to(venv_root))
        in_venv_packages = in_venv and bool(
            {"site-packages", "dist-packages"} & set(root_path.relative_to(venv_root).parts)
        )
        for name in (*directories, *files):
            if name in SEALED_EVIDENCE_MARKERS and not (name == "manifest.json" and in_venv_packages):
                raise ValueError("asset_delete_protected_evidence")
            entry = root_path / name
            if not entry.is_symlink():
                continue
            if in_venv:
                continue
            if is_prepared:
                link_target = (entry.parent / os.readlink(entry)).resolve(strict=False)
                if link_target.is_relative_to(resolved):
                    continue
            raise ValueError("asset_delete_symlink_refused")
    shutil.rmtree(resolved)
    return {"deleted": True, "removed": str(resolved)}


def _is_usable_binary(exe_path: Path, dest_real: Path) -> bool:
    if not exe_path.is_file() or exe_path.is_symlink():
        return False
    try:
        resolved = exe_path.resolve(strict=True)
        if not resolved.is_relative_to(dest_real):
            return False
        if os.name != "nt" and (resolved.stat().st_mode & 0o111) == 0:
            return False
    except OSError:
        return False
    return True


def _receipt_matches_request(doc: dict[str, Any], params: dict) -> bool:
    req_profile = str(params.get("runtime_profile") or "").strip()
    if req_profile and str(doc.get("profile") or "").strip() != req_profile:
        return False
    archives = doc.get("archives")
    by_role = (
        {
            str(item.get("role") or ""): item
            for item in archives
            if isinstance(item, dict)
        }
        if isinstance(archives, list)
        else {}
    )
    checks = (
        ("engine", str(params.get("source_url") or "").strip(), str(params.get("expected_sha256") or "").strip().lower()),
        ("runtime", str(params.get("runtime_source_url") or "").strip(), str(params.get("runtime_expected_sha256") or "").strip().lower()),
    )
    for role, req_url, req_sha in checks:
        if not req_url and not req_sha:
            continue
        entry = by_role.get(role)
        if entry is None:
            return False
        if req_url and str(entry.get("source_url") or entry.get("url") or "").strip() != req_url:
            return False
        if req_sha and str(entry.get("sha256") or "").strip().lower() != req_sha:
            return False
    return True


def _prepared_runtimes_match(doc: dict[str, Any], source_url: str, params: dict) -> bool:
    try:
        specs = normalize_runtime_specs(
            source_url,
            runtime_profile=params.get("runtime_profile"),
            runtime_url=params.get("runtime_source_url"),
            runtime_expected_sha256=params.get("runtime_expected_sha256"),
            runtime_sources=params.get("runtime_sources"),
        )
    except PreparationError:
        return False
    if not specs:
        return True
    recorded = doc.get("runtime_archives")
    if not isinstance(recorded, list) or len(recorded) < len(specs):
        return False
    for spec in specs:
        req_url = spec.source.url
        req_sha = (spec.expected_sha256 or "").lower()
        if not any(
            isinstance(rec, dict)
            and str(rec.get("source_url") or "").strip() == req_url
            and (not req_sha or str(rec.get("sha256") or "").strip().lower() == req_sha)
            for rec in recorded
        ):
            return False
    return True


def can_reuse_prepared_upgrade_dest(
    destination: Path, expected_family: str, params: dict
) -> bool:
    """Return True if destination already holds a verified binary engine matching upgrade params."""
    if not destination.is_dir() or destination.is_symlink():
        return False
    if read_managed_engine_family(destination) != expected_family:
        return False
    dest_real = destination.resolve(strict=True)
    wants_profile = bool(str(params.get("runtime_profile") or "").strip())
    if not wants_profile and (doc := _read_json_dict(destination / "engine-prepare.json")) is not None:
        req_url = str(params.get("source_url") or "").strip()
        doc_url = str(doc.get("source_url") or "").strip()
        if req_url and doc_url != req_url:
            return False
        req_sha = str(params.get("expected_sha256") or "").strip().lower()
        if req_sha and str(doc.get("sha256") or "").strip().lower() != req_sha:
            return False
        if not _prepared_runtimes_match(doc, req_url or doc_url, params):
            return False
        exe_raw = doc.get("engine")
        return isinstance(exe_raw, str) and bool(exe_raw.strip()) and _is_usable_binary(
            Path(exe_raw), dest_real
        )
    if (doc := _read_json_dict(destination / "runtime-receipt.json")) is not None:
        if not _receipt_matches_request(doc, params):
            return False
        rel_bin = doc.get("engine_binary")
        if not isinstance(rel_bin, str) or not rel_bin.strip():
            return False
        exe_path = destination / Path(*PureWindowsPath(rel_bin).parts)
        return _is_usable_binary(exe_path, dest_real)
    return False


@dataclass(slots=True)
class EngineDownloadPlan:
    destination: Path
    in_place_upgrade: bool = False
    cleanup_only: bool = False
    replace_unit: Path | None = None


def plan_engine_download(
    params: dict,
    *,
    managed: bool,
    workspaces: list[Path],
    default_dest: Path,
    supervisor: Any,
    jobs: Any,
) -> EngineDownloadPlan:
    """Validate upgrade/replace_path options and return the target download plan."""
    from inferyard.node.rpc import RPCError

    upgrade = params.get("upgrade", False)
    if not isinstance(upgrade, bool):
        raise ValueError("upgrade must be a boolean")
    replace_raw = params.get("replace_path")
    if replace_raw is not None and (
        not isinstance(replace_raw, str) or not replace_raw.strip() or "\x00" in replace_raw
    ):
        raise ValueError("replace_path must be a non-empty string")
    if replace_raw is not None and not upgrade:
        raise ValueError("replace_path requires upgrade=true")
    workspace = replace_target_workspace(replace_raw, workspaces)
    expected_family = str(params.get("family") or "").strip()
    if upgrade and not expected_family:
        raise ValueError("family is required for engine upgrade")

    if upgrade and managed:
        if replace_raw:
            unit = resolve_managed_engine_unit(replace_raw, workspace)
            if unit is None:
                raise RPCError("not_found", "managed engine venv not found")
            destination = unit
        else:
            destination = default_dest
            if not destination.is_dir():
                raise RPCError("not_found", "managed engine venv not found")
        validate_managed_venv_target(destination, expected_family)
        if getattr(jobs, "has_active_jobs", lambda: False)():
            raise RPCError("run_active", "benchmark run is active on this node")
        if is_engine_dir_in_use(destination, supervisor):
            raise RPCError("service_active", "engine is in use by an active service")
        return EngineDownloadPlan(destination=destination, in_place_upgrade=True)

    destination = default_dest
    replace_unit: Path | None = None
    cleanup_only = False
    if replace_raw:
        replace_unit = resolve_managed_engine_unit(replace_raw, workspace)
        if replace_unit is None:
            raise ValueError("replace_path must point to a managed engine directory")
        if replace_unit == destination.resolve(strict=False):
            raise RPCError("conflict", "upgrade destination matches replace_path")
        old_family = read_managed_engine_family(replace_unit)
        if not old_family or old_family != expected_family:
            raise ValueError("replace_path family mismatch")
        if getattr(jobs, "has_active_jobs", lambda: False)():
            raise RPCError("run_active", "benchmark run is active on this node")
        if is_engine_dir_in_use(replace_unit, supervisor):
            raise RPCError("service_active", "engine is in use by an active service")
        if destination.exists() and can_reuse_prepared_upgrade_dest(
            destination, expected_family, params
        ):
            cleanup_only = True
    return EngineDownloadPlan(
        destination=destination, cleanup_only=cleanup_only, replace_unit=replace_unit
    )


def cleanup_replaced_engine(
    replace_unit: Path,
    destination: Path,
    workspaces: list[Path],
    supervisor: Any,
    jobs: Any,
) -> dict | None:
    """Safely remove a replaced managed engine dir; return an error dict if refused or failed."""
    if replace_unit == destination.resolve(strict=False):
        return None
    if getattr(jobs, "has_active_jobs", lambda: False)():
        return {"code": "run_active", "message": "benchmark run is active"}
    if is_engine_dir_in_use(replace_unit, supervisor):
        return {"code": "service_active", "message": "old engine is in use"}
    try:
        workspace = replace_target_workspace(str(replace_unit), workspaces)
        removed = delete_managed_engine_dir(replace_unit, workspace)
    except (OSError, ValueError) as exc:
        return {"code": "cleanup_failed", "message": str(exc) or type(exc).__name__}
    if removed is None:
        return {"code": "cleanup_failed", "message": "replace_path is not a managed engine directory"}
    return None
