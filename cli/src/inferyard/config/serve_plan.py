"""Lightweight standalone serve plan builder without hashing or benchmark recipes."""

from __future__ import annotations

import hashlib
import os
import platform
from pathlib import Path
from typing import Protocol

from inferyard import SCHEMA_VERSION
from inferyard._io import atomic_write_json
from inferyard.config.local_engines.candidate_batch import default_llama_cpp_backend, validate_port
from inferyard.config.local_engines.launch import StartupOptions, startup
from inferyard.config.local_engines.polystrata import (
    inspect_polystrata_payload, resolve_polystrata_model,
)
from inferyard.config.local_engines.polystrata_assets import polystrata_bases, select_polystrata_config
from inferyard.contracts.engine_profiles import (
    DIRECTORY_FAMILIES, LOCAL_ADAPTER, STRATA_SERVER_FAMILIES,
)
from inferyard.contracts.json_digest import JSONRecord
from inferyard.contracts.validation import json_bytes, strict_json_loads, validate_document
from inferyard.errors import PreflightError
from inferyard.platforms.gguf_metadata import (
    is_auxiliary_gguf, read_gguf_tensor_count, read_metadata,
)
from inferyard.platforms.local_engines.installation import read_installation
from inferyard.platforms.local_engines.detect import vllm_venv_supports_metal
from inferyard.platforms.model_assets import read_directory_config_details
from inferyard.platforms.ninfer_metadata import inspect_ninfer_file
from inferyard.provisioning.preparation_io import PreparationError, read_json
from inferyard.provisioning.runtime_archive import NINFER_BINARIES
from inferyard.provisioning.runtime_profiles import output_files
from inferyard.provisioning.runtime_verification import inside_file, validate_receipt_document


class _ServePrepareRequest(Protocol):
    model_path: Path
    context_size: int
    port: int | None
    out: Path
    installation: Path | None
    engine_path: Path | None
    runtime_receipt: Path | None


def _write_atomic_json(path: Path, payload: dict) -> None:
    atomic_write_json(path, payload, prefix=f".{path.name}.", sync_parent=False)


def _context_unsupported(requested: int, maximum: int | None) -> PreparationError:
    details = {"requested_context_size": requested, "max_context_size": maximum} if type(maximum) is int and maximum > 0 else None
    return PreparationError("model_context_unsupported", details=details)


def _check_gguf_context(model: Path, context_size: int, *, cap: int | None = None) -> JSONRecord:
    try:
        metadata = read_metadata(model)
    except (OSError, ValueError, UnicodeError) as exc:
        raise PreparationError("invalid_or_unreadable_gguf") from exc
    if is_auxiliary_gguf(model, metadata, tensor_count=read_gguf_tensor_count(model)):
        raise PreparationError("auxiliary_gguf_not_standalone")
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


def _scan_directory_weight_flags(model_dir: Path) -> tuple[bool, bool, bool] | None:
    try:
        names = [entry.name.lower() for entry in model_dir.iterdir()]
    except OSError:
        return None
    has_st = any(name.endswith(".safetensors") for name in names)
    has_bin = any(name.startswith("pytorch_model") and name.endswith(".bin") for name in names)
    has_qcfg = any(name in ("quantize_config.json", "quantization_config.json") for name in names)
    return has_st, has_bin, has_qcfg


def _check_directory_engine_compat(
    model_dir: Path, family: str, system: str, *, executable: str | None = None
) -> None:
    if (flags := _scan_directory_weight_flags(model_dir)) is None:
        return
    has_st, has_bin, has_qcfg = flags
    cfg = model_dir / "config.json"
    _, _, quant = read_directory_config_details(
        cfg if cfg.is_file() else None,
        has_safetensors=has_st,
        has_pytorch_bin=has_bin,
        has_quantize_config=has_qcfg,
    )
    if family in ("mlx-lm", "omlx") and quant in ("hf_quant", "pytorch_bin"):
        raise PreparationError("directory_quant_incompatible")
    if family == "vllm" and quant == "mlx":
        if system != "Darwin" or (executable and vllm_venv_supports_metal(executable) is False):
            raise PreparationError("directory_quant_incompatible")


def _ensure_mlx_hf_cache_env(env: dict[str, str], out: Path) -> dict[str, str]:
    candidates = [
        *(Path(p) for p in (env.get("HF_HUB_CACHE"), os.environ.get("HF_HUB_CACHE")) if p),
        *(Path(p) / "hub" for p in (env.get("HF_HOME"), os.environ.get("HF_HOME")) if p),
        Path.home() / ".cache" / "huggingface" / "hub",
    ]
    if any(cand.is_dir() for cand in candidates):
        return env
    cache_dir = out / "hf-hub-cache"
    cache_dir.mkdir(parents=True, exist_ok=True)
    return {**env, "HF_HUB_CACHE": str(cache_dir)}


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
        "schema_version": SCHEMA_VERSION, "argv": argv, "environment": environment,
        "working_directory": working_directory, "endpoint": f"http://127.0.0.1:{port}",
        "model_path": str(model), "model_kind": model_kind, "context_size": context_size,
        "family": family, "adapter": adapter, "local": local,
    }


def _resolve_existing_file(path: Path) -> Path:
    try:
        resolved = path.resolve(strict=True)
    except OSError as exc:
        raise PreparationError("invalid_input") from exc
    if not resolved.is_file():
        raise PreparationError("invalid_input")
    return resolved


def _reject_logical_auxiliary_gguf(raw_path: Path | None, resolved: Path) -> None:
    if raw_path is not None and raw_path != resolved and is_auxiliary_gguf(raw_path):
        raise PreparationError("auxiliary_gguf_not_standalone")


def _prepare_community_ninfer(request: _ServePrepareRequest, model: Path, port: int) -> JSONRecord:
    if request.engine_path is None:
        raise PreparationError("invalid_input")
    executable = _resolve_existing_file(request.engine_path)
    if executable.name.lower() not in NINFER_BINARIES:
        raise PreparationError("invalid_input")
    info = _check_ninfer_context(model, request.context_size)
    args, cwd = startup(
        {"family": "ninfer", "working_directory": str(executable.parent)},
        model, info.get("name") or model.stem, request.context_size, port,
        options=StartupOptions(standalone=True),
    )
    return _serve_plan_doc(
        argv=[str(executable), *args], environment={}, working_directory=cwd, port=port,
        model=model, model_kind="ninfer", context_size=request.context_size,
        family="ninfer", adapter=LOCAL_ADAPTER, local=False,
    )


def _prepare_community(request: _ServePrepareRequest, model: Path, out: Path, port: int) -> JSONRecord:
    if request.runtime_receipt is None and model.is_file() and model.suffix.lower() == ".ninfer":
        return _prepare_community_ninfer(request, model, port)
    if not model.is_file() or model.suffix.lower() != ".gguf":
        raise PreparationError("invalid_input")
    _reject_logical_auxiliary_gguf(request.model_path, model)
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


def _check_strata_context(asset: Path, context_size: int, declared_limit: int | None) -> None:
    if asset.is_file() and asset.suffix.lower() == ".gguf":
        _check_gguf_context(asset, context_size, cap=declared_limit)
        if declared_limit is not None and context_size > declared_limit:
            raise _context_unsupported(context_size, declared_limit)
        return
    dir_limit = _directory_context_limit(asset) if asset.is_dir() else None
    limits = [v for v in (declared_limit, dir_limit) if v is not None]
    if limits and context_size > (max_ctx := min(limits)):
        raise _context_unsupported(context_size, max_ctx)


def _prepare_strata_model(
    installation: JSONRecord, model: Path, out: Path, context_size: int, port: int,
) -> tuple[Path, Path | None, str, str]:
    asset, cfg_path, derived_cfg, _, _, served, _ = resolve_polystrata_model(
        installation, model, out, context_size, system=platform.system(),
        served_model=None, port=port, include_vision=True, managed_log_path=out / "strata-engine.log",
    )
    _check_strata_context(asset, context_size, _polystrata_declared_context(installation, model))
    model_kind = "gguf" if model.is_file() and model.suffix.lower() == ".gguf" else "strata_pack"
    if derived_cfg is not None:
        cfg_path = out / f"strata-serve-{hashlib.sha256(json_bytes(derived_cfg)).hexdigest()[:12]}.json"
        _write_atomic_json(cfg_path, derived_cfg)
    return asset, cfg_path, served, model_kind


def _prepare_directory_model(
    family: str, model: Path, context_size: int, *, executable: str | None = None
) -> tuple[str, str, str | None]:
    if not model.is_dir():
        raise PreparationError("invalid_input")
    _check_directory_engine_compat(model, family, platform.system(), executable=executable)
    maximum = _directory_context_limit(model)
    if maximum is None or context_size > maximum:
        raise _context_unsupported(context_size, maximum)
    return model.name, "directory", None


def _prepare_family_model(
    family: str, installation: JSONRecord, model: Path, context_size: int,
    *, logical_path: Path | None = None,
) -> tuple[str, str, str | None]:
    if family == "llama-cpp":
        if not model.is_file() or model.suffix.lower() != ".gguf":
            raise PreparationError("invalid_input")
        _reject_logical_auxiliary_gguf(logical_path, model)
        served = str(_check_gguf_context(model, context_size).get("general.name") or model.stem)
        backend = default_llama_cpp_backend(Path(str(installation["executable"])), "Darwin") if platform.system() == "Darwin" else None
        return served, "gguf", backend
    if family == "ninfer":
        if not model.is_file() or model.suffix.lower() != ".ninfer":
            raise PreparationError("invalid_input")
        return str(_check_ninfer_context(model, context_size).get("name") or model.stem), "ninfer", None
    if family in DIRECTORY_FAMILIES:
        raw_exec = installation.get("executable")
        return _prepare_directory_model(
            family, model, context_size, executable=raw_exec if isinstance(raw_exec, str) else None
        )
    raise PreparationError("serve_family_unsupported")


def _prepare_installation(request: _ServePrepareRequest, model: Path, out: Path, port: int) -> JSONRecord:
    inst_target = request.installation
    if inst_target is None:
        raise PreparationError("invalid_input")
    inst_path = inst_target / "installation.json" if inst_target.is_dir() else inst_target
    try:
        installation = read_installation(inst_path)
    except PreflightError as exc:
        raise PreparationError(str(exc)) from exc
    family = str(installation["family"])

    polystrata_config_path: Path | None = None
    backend: str | None = None
    resolved_model = model
    if family in STRATA_SERVER_FAMILIES:
        resolved_model, polystrata_config_path, served, model_kind = _prepare_strata_model(
            installation, model, out, request.context_size, port
        )
    else:
        served, model_kind, backend = _prepare_family_model(
            family, installation, model, request.context_size, logical_path=request.model_path
        )

    omlx_base: Path | None = None
    if family == "omlx":
        omlx_base = out / "omlx-base"
        omlx_base.mkdir(parents=True, exist_ok=True)
    args, cwd = startup(
        installation, resolved_model, served, request.context_size, port,
        options=StartupOptions(
            polystrata_config=polystrata_config_path,
            omlx_base_path=omlx_base,
            standalone=True,
            backend=backend,
        ),
    )
    environment = {str(k): str(v) for k, v in dict(installation["environment"]).items()}
    if family in ("mlx-lm", "omlx"):
        environment = _ensure_mlx_hf_cache_env(environment, out)
    return _serve_plan_doc(
        argv=[str(installation["executable"]), *args], environment=environment,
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
