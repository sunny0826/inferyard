"""Lightweight standalone serve plan builder without hashing or benchmark recipes."""

from __future__ import annotations

import hashlib
import platform
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard.config.local_engines.candidate_batch import default_llama_cpp_backend, validate_port
from inferyard.config.local_engines.launch import startup
from inferyard.config.local_engines.polystrata import (
    inspect_polystrata_payload,
    resolve_polystrata_model,
)
from inferyard.config.local_engines.polystrata_config import (
    polystrata_bases,
    select_polystrata_config,
)
from inferyard.contracts.engine_profiles import (
    DIRECTORY_FAMILIES,
    LOCAL_ADAPTER,
    STRATA_SERVER_FAMILIES,
)
from inferyard.contracts.validation import json_bytes, strict_json_loads, validate_document
from inferyard.errors import PreflightError
from inferyard.platforms.gguf_metadata import read_metadata
from inferyard.platforms.local_engines.installation import read_installation
from inferyard.platforms.ninfer_metadata import inspect_ninfer_file
from inferyard.provisioning.preparation_io import (
    PreparationError,
    atomic_write_bytes,
    json_bytes as prep_json_bytes,
    read_json,
)
from inferyard.provisioning.runtime_archive import NINFER_BINARIES
from inferyard.provisioning.runtime_profiles import output_files
from inferyard.provisioning.runtime_verification import inside_file, validate_receipt_document

_UNSUPPORTED_SERVE_FAMILIES = ("lmstudio",)


def _write_atomic_json(path: Path, payload: dict) -> None:
    atomic_write_bytes(path, prep_json_bytes(payload), prefix=f".{path.name}.", sync_parent=False)


def _context_unsupported(requested: int, maximum: int | None) -> PreparationError:
    details = {"requested_context_size": requested, "max_context_size": maximum} if type(maximum) is int and maximum > 0 else None
    return PreparationError("model_context_unsupported", details=details)


def _check_gguf_context(model: Path, context_size: int, *, cap: int | None = None) -> dict:
    try:
        metadata = read_metadata(model)
    except (OSError, ValueError, UnicodeError) as exc:
        raise PreparationError("invalid_or_unreadable_gguf") from exc
    arch = metadata.get("general.architecture")
    maximum = metadata.get(f"{arch}.context_length") if isinstance(arch, str) else None
    if type(maximum) is not int or maximum <= 0:
        raise PreparationError("model_context_unsupported")
    effective = min(maximum, cap) if type(cap) is int and cap > 0 else maximum
    if context_size > effective:
        raise _context_unsupported(context_size, effective)
    return metadata


def _directory_context_limit(model_dir: Path) -> int | None:
    if not (config_path := model_dir / "config.json").is_file():
        return None
    try:
        raw = strict_json_loads(config_path.read_text(encoding="utf-8"))
    except (OSError, ValueError, UnicodeError):
        return None
    if not isinstance(raw, dict):
        return None
    text_config = raw.get("text_config")
    candidates = (raw.get("max_position_embeddings"), text_config.get("max_position_embeddings") if isinstance(text_config, dict) else None)
    return next((v for v in candidates if type(v) is int and v > 0), None)


def _polystrata_declared_context(installation: dict, model_input: Path) -> int | None:
    if (config_file := select_polystrata_config(model_input)) is None:
        return None
    payload = read_json(config_file, "polystrata_config_invalid")
    if not isinstance(payload, dict):
        return None
    return inspect_polystrata_payload(payload, config_file, polystrata_bases(installation, config_file))[1]


def _resolve_receipt_engine(receipt_path: Path) -> tuple[Path, str]:
    profile, root = validate_receipt_document(receipt_path)
    _, manifest_rel, _, expected = output_files(profile["members"])
    try:
        if read_json(inside_file(root, manifest_rel), "runtime_asset_mismatch") != profile["libraries"]:
            raise PreparationError("runtime_asset_mismatch")
        for relative, member in expected.items():
            if inside_file(root, relative).stat().st_size != member["bytes"]:
                raise PreparationError("runtime_asset_mismatch")
        return inside_file(root, profile["engine_binary"]).resolve(strict=True), profile["mode"]
    except OSError as exc:
        raise PreparationError("runtime_asset_mismatch") from exc


def _check_ninfer_context(model: Path, context_size: int) -> dict:
    info = inspect_ninfer_file(model)
    if info.get("status") != "available":
        raise PreparationError("invalid_or_unreadable_ninfer")
    if type(maximum := info.get("context_length")) is int and maximum > 0 and context_size > maximum:
        raise _context_unsupported(context_size, maximum)
    return info


def _serve_plan_doc(
    *, argv: list[str], environment: dict, working_directory: str, port: int,
    model: Path, model_kind: str, context_size: int, family: str, adapter: str, local: bool,
) -> dict:
    return {
        "schema_version": SCHEMA_VERSION,
        "argv": argv,
        "environment": environment,
        "working_directory": working_directory,
        "endpoint": f"http://127.0.0.1:{port}",
        "model_path": str(model),
        "model_kind": model_kind,
        "context_size": context_size,
        "family": family,
        "adapter": adapter,
        "local": local,
    }


def _resolve_existing_file(path: Path) -> Path:
    try:
        resolved = path.resolve(strict=True)
    except OSError as exc:
        raise PreparationError("invalid_input") from exc
    if not resolved.is_file():
        raise PreparationError("invalid_input")
    return resolved


def _prepare_community(request, model: Path, out: Path, port: int) -> dict:
    if request.runtime_receipt is None and model.is_file() and model.suffix.lower() == ".ninfer":
        executable = _resolve_existing_file(request.engine_path)
        if executable.name.lower() not in NINFER_BINARIES:
            raise PreparationError("invalid_input")
        info = _check_ninfer_context(model, request.context_size)
        args, cwd = startup(
            {"family": "ninfer", "working_directory": str(executable.parent)},
            model, info.get("name") or model.stem, request.context_size, port, standalone=True,
        )
        return _serve_plan_doc(
            argv=[str(executable), *args], environment={}, working_directory=cwd, port=port,
            model=model, model_kind="ninfer", context_size=request.context_size,
            family="ninfer", adapter=LOCAL_ADAPTER, local=False,
        )
    if not model.is_file() or model.suffix.lower() != ".gguf":
        raise PreparationError("invalid_input")
    metadata = _check_gguf_context(model, request.context_size)
    if request.runtime_receipt is not None:
        executable, mode = _resolve_receipt_engine(request.runtime_receipt)
        ngl = "auto" if mode == "cuda" else "0"
    else:
        executable = _resolve_existing_file(request.engine_path)
        system = platform.system()
        backend = default_llama_cpp_backend(executable, system)
        ngl = "0" if backend == "cpu" else "99" if system == "Darwin" else "auto"
    argv = [
        str(executable), "-m", str(model), "-ngl", ngl, "-c", str(request.context_size),
        "--metrics", "--host", "127.0.0.1", "--port", str(port), "--jinja", "--alias",
        metadata.get("general.name") or model.stem,
    ]
    return _serve_plan_doc(
        argv=argv, environment={}, working_directory=str(executable.parent), port=port,
        model=model, model_kind="gguf", context_size=request.context_size,
        family="llama-cpp", adapter="prism_llama_server_v1", local=False,
    )


def _prepare_installation(request, model: Path, out: Path, port: int) -> dict:
    inst_path = request.installation / "installation.json" if request.installation.is_dir() else request.installation
    try:
        installation = read_installation(inst_path)
    except PreflightError as exc:
        raise PreparationError(str(exc)) from exc
    family = installation["family"]
    if family in _UNSUPPORTED_SERVE_FAMILIES:
        raise PreparationError("serve_family_unsupported")

    polystrata_config_path = backend = None
    resolved_model = model
    if family in STRATA_SERVER_FAMILIES:
        asset, polystrata_config_path, derived_cfg, _, _, served, _ = resolve_polystrata_model(
            installation, model, out, request.context_size, system=platform.system(),
            served_model=None, port=port, include_vision=True, managed_log_path=out / "strata-engine.log",
        )
        declared_limit = _polystrata_declared_context(installation, model)
        if asset.is_file() and asset.suffix.lower() == ".gguf":
            _check_gguf_context(asset, request.context_size, cap=declared_limit)
            if declared_limit is not None and request.context_size > declared_limit:
                raise _context_unsupported(request.context_size, declared_limit)
        else:
            limits = [v for v in (declared_limit, _directory_context_limit(asset) if asset.is_dir() else None) if v is not None]
            if limits and request.context_size > (max_ctx := min(limits)):
                raise _context_unsupported(request.context_size, max_ctx)
        model_kind = "gguf" if model.is_file() and model.suffix.lower() == ".gguf" else "strata_pack"
        resolved_model = asset
        if derived_cfg is not None:
            polystrata_config_path = out / f"strata-serve-{hashlib.sha256(json_bytes(derived_cfg)).hexdigest()[:12]}.json"
            _write_atomic_json(polystrata_config_path, derived_cfg)
    elif family == "llama-cpp":
        if not model.is_file() or model.suffix.lower() != ".gguf":
            raise PreparationError("invalid_input")
        served, model_kind = _check_gguf_context(model, request.context_size).get("general.name") or model.stem, "gguf"
        if platform.system() == "Darwin":
            backend = default_llama_cpp_backend(Path(installation["executable"]), "Darwin")
    elif family == "ninfer":
        if not model.is_file() or model.suffix.lower() != ".ninfer":
            raise PreparationError("invalid_input")
        served, model_kind = _check_ninfer_context(model, request.context_size).get("name") or model.stem, "ninfer"
    elif family in DIRECTORY_FAMILIES:
        if not model.is_dir():
            raise PreparationError("invalid_input")
        maximum = _directory_context_limit(model)
        if maximum is None or request.context_size > maximum:
            raise _context_unsupported(request.context_size, maximum)
        served, model_kind = model.name, "directory"
    else:
        raise PreparationError("serve_family_unsupported")

    args, cwd = startup(
        installation, resolved_model, served, request.context_size, port,
        polystrata_config=polystrata_config_path, standalone=True, backend=backend,
    )
    return _serve_plan_doc(
        argv=[installation["executable"], *args], environment=dict(installation["environment"]),
        working_directory=cwd, port=port, model=model, model_kind=model_kind,
        context_size=request.context_size, family=family, adapter=LOCAL_ADAPTER, local=True,
    )


def prepare(request) -> dict:
    if type(request.context_size) is not int or request.context_size <= 0:
        raise PreparationError("invalid_input")
    port = validate_port(request.port)
    try:
        model = request.model_path.resolve(strict=True)
    except OSError as exc:
        raise PreparationError("invalid_input") from exc
    if request.out.is_symlink() or (request.out.exists() and not request.out.is_dir()):
        raise PreparationError("invalid_input")
    request.out.mkdir(parents=True, exist_ok=True)
    out = request.out.resolve(strict=True)
    plan = _prepare_installation(request, model, out, port) if request.installation is not None else _prepare_community(request, model, out, port)
    validate_document("serve_plan", plan)
    plan_path = out / "serve-plan.json"
    _write_atomic_json(plan_path, plan)
    return {"plan_path": str(plan_path), **plan}
