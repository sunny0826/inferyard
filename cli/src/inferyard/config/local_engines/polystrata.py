"""PolyStrata candidate model resolution, GGUF sharing, and backend selection."""

from __future__ import annotations

from pathlib import Path

from inferyard.contracts.engine_profiles import POLYSTRATA_SUPPORTED_GGUF_ARCHS
from inferyard.contracts.local_engines import _SECRET_KEY_PATTERN, has_embedded_url_credentials
from inferyard.platforms.gguf_metadata import read_metadata
from inferyard.platforms.local_engines.detect_polystrata import (
    find_polystrata_engine_binaries, read_build_backend,
)
from inferyard.provisioning.preparation_io import PreparationError, read_json

from .candidate_batch import raise_context_for_target
from .polystrata_assets import (
    LEGACY_MODEL_PATH_KEYS as _LEGACY_MODEL_PATH_KEYS, TOKENIZER_PATH_KEYS as _TOKENIZER_PATH_KEYS,
    discover_polystrata_lib_dirs, discover_polystrata_tokenizer_dir,
    extract_arg_value as _extract_arg_value, fallback_config_dir_asset, ordered_bases,
    polystrata_bases, resolve_ref as _resolve_ref, select_polystrata_config,
)
from .polystrata_rebind import rebind_or_keep_polystrata_config
from .strata_qwen4 import is_qwen4_payload, validate_qwen4_assets

UPSTREAM_DEFAULT_CONTEXT = 4096
_SECRET_FLAGS = frozenset({"--api-key", "--api-key-file", "--token", "--hf-token"})


def _has_secret_mapping(mapping: dict) -> bool:
    return any(
        ((_SECRET_KEY_PATTERN.search(str(k).upper()) is not None or "AUTHORIZATION" in str(k).upper()) and str(v).strip())
        or has_embedded_url_credentials(str(v))
        for k, v in mapping.items()
    )


def check_no_plaintext_credentials(payload: dict) -> None:
    """Reject plaintext credentials in PolyStrata JSON configs (use env vars instead)."""
    api_key = payload.get("api_key")
    if (isinstance(api_key, str) and api_key.strip()) or api_key not in (None, ""):
        raise PreparationError("polystrata_plaintext_credential_rejected")
    if isinstance(args := payload.get("args"), list) and any(
        isinstance(x, str) and x.split("=", 1)[0].lower() in _SECRET_FLAGS for x in args
    ):
        raise PreparationError("polystrata_plaintext_credential_rejected")
    if isinstance(env := payload.get("env"), dict) and _has_secret_mapping(env):
        raise PreparationError("polystrata_plaintext_credential_rejected")
    for mcp_key in ("mcp_servers", "mcpServers"):
        if isinstance(mcp := payload.get(mcp_key), dict):
            for entry in mcp.values():
                if isinstance(entry, dict) and any(
                    isinstance(sub := entry.get(k), dict) and _has_secret_mapping(sub)
                    for k in ("headers", "env")
                ):
                    raise PreparationError("polystrata_plaintext_credential_rejected")


def _check_gguf_arch(gguf_path: Path) -> dict:
    try:
        metadata = read_metadata(gguf_path)
    except (OSError, ValueError, UnicodeError) as exc:
        raise PreparationError("invalid_input") from exc
    if not isinstance(arch := metadata.get("general.architecture"), str) or arch not in POLYSTRATA_SUPPORTED_GGUF_ARCHS:
        raise PreparationError("polystrata_gguf_architecture_unsupported")
    return metadata


def _is_poly_config(payload: dict) -> bool:
    if payload.get("engine") == "strata-poly":
        return True
    if isinstance(exe := payload.get("exe"), str) and exe.strip():
        exe_path = Path(exe.strip())
        return exe_path.stem.lower() in ("strata-poly", "strata-glm") or "engine-poly" in (p.lower() for p in exe_path.parts)
    return False


def _discover_tokenizer_dir(installation: dict, model_input: Path) -> Path | None:
    return discover_polystrata_tokenizer_dir(
        installation, model_input,
        inspect_payload=lambda payload, cfg, bases: inspect_polystrata_payload(payload, cfg, bases, check_credentials=False),
    )


def inspect_polystrata_payload(
    payload: dict, config_file: Path, bases: tuple[Path, ...], *, check_credentials: bool = True
) -> tuple[Path | None, int | None, str | None, Path | None]:
    """Parse a PolyStrata JSON payload -> (model_asset, context, model_flag, fallback_tokenizer)."""
    if check_credentials:
        check_no_plaintext_credentials(payload)
    base_tuple = ordered_bases(payload, bases, reject_symlink=False)
    args = payload.get("args") if isinstance(payload.get("args"), list) else []

    model_asset: Path | None = None
    model_flag: str | None = None
    for flag in ("--model", "--native", "--pack"):
        _, raw_val = _extract_arg_value(args, flag)
        if raw_val and raw_val.strip() and (resolved := _resolve_ref(raw_val.strip(), base_tuple)):
            model_asset, model_flag = resolved, flag
            break
    if model_asset is None:
        for key in _LEGACY_MODEL_PATH_KEYS:
            if isinstance(raw := payload.get(key), str) and raw.strip() and (resolved := _resolve_ref(raw.strip(), base_tuple)):
                model_asset, model_flag = resolved, f"key:{key}"
                break

    _, raw_ctx = _extract_arg_value(args, "--max-context")
    if raw_ctx is None:
        _, raw_ctx = _extract_arg_value(args, "--max-ctx")
    existing_ctx: int | None = None
    if raw_ctx is not None:
        try:
            if (parsed_ctx := int(raw_ctx)) > 0:
                existing_ctx = parsed_ctx
        except ValueError:
            pass
    if existing_ctx is None and type(cfg_ctx := payload.get("context")) is int and cfg_ctx > 0:
        existing_ctx = cfg_ctx

    fallback_tokenizer = next(
        (
            resolved for key in _TOKENIZER_PATH_KEYS
            if isinstance(raw := payload.get(key), str) and raw.strip()
            and (resolved := _resolve_ref(raw.strip(), base_tuple)) is not None
        ),
        None,
    )
    if check_credentials and model_asset is not None:
        validate_qwen4_assets(payload, model_asset, base_tuple, _resolve_ref)
    return model_asset, existing_ctx, model_flag, fallback_tokenizer


def _resolve_existing_json(
    installation: dict, config_file: Path, out_dir: Path, context_size: int | None, *,
    system: str, served_model: str | None, default_asset_dir: Path | None = None,
    include_vision: bool = True, managed_log_path: Path | None = None, min_context: int | None = None,
) -> tuple[Path, Path, dict | None, int, Path | None, str, Path | None, str | None]:
    payload = read_json(config_file, "polystrata_config_invalid")
    if not isinstance(payload, dict):
        raise PreparationError("polystrata_config_invalid")
    base_tuple = polystrata_bases(installation, config_file)
    orig_bases = ordered_bases(payload, base_tuple, reject_symlink=True)
    model_asset, existing_ctx, model_flag, fallback_tokenizer = inspect_polystrata_payload(payload, config_file, base_tuple)
    if model_asset is None:
        model_asset = default_asset_dir or fallback_config_dir_asset(config_file)
        if model_asset is None:
            raise PreparationError("polystrata_config_model_missing")

    is_poly = _is_poly_config(payload)
    if model_asset.is_file() and model_asset.suffix.lower() == ".gguf" and is_poly:
        _check_gguf_arch(model_asset)

    explicit_backend = payload["backend"].strip().lower() if isinstance(payload.get("backend"), str) and payload["backend"].strip() else None
    effective_existing_ctx = existing_ctx if existing_ctx is not None else UPSTREAM_DEFAULT_CONTEXT
    effective_override = context_size
    if effective_override is None and (raised := raise_context_for_target(effective_existing_ctx, min_context, model_asset)) > effective_existing_ctx:
        effective_override = raised
    resolved_context = effective_override if effective_override is not None else effective_existing_ctx
    json_model_name = payload["model_name"].strip() if isinstance(payload.get("model_name"), str) and payload["model_name"].strip() else None
    if served_model and json_model_name and served_model != json_model_name and is_qwen4_payload(payload):
        raise PreparationError("polystrata_served_model_alias_unsupported")
    resolved_served = served_model or json_model_name or "inferyard-local-model"

    derived_path, derived_payload, target_exe = rebind_or_keep_polystrata_config(
        payload, installation, out_dir, orig_bases,
        model_asset=model_asset, model_flag=model_flag, existing_ctx=existing_ctx,
        resolved_context=resolved_context, context_size=effective_override,
        json_model_name=json_model_name, resolved_served=resolved_served,
        served_model=served_model, is_poly=is_poly, system=system,
        include_vision=include_vision, managed_log_path=managed_log_path,
    )
    return (
        model_asset, derived_path if derived_path is not None else config_file,
        derived_payload, resolved_context, fallback_tokenizer, resolved_served,
        target_exe.parent, explicit_backend,
    )


def resolve_polystrata_model(
    installation: dict, model_input: Path, out_dir: Path, context_size: int | None, *,
    system: str, served_model: str | None, port: int, include_vision: bool = True,
    managed_log_path: Path | None = None, min_context: int | None = None,
) -> tuple[Path, Path, dict | None, int, Path | None, str, str]:
    """Resolve GGUF, strata-*.json, or pack dir -> (asset, cfg, derived, ctx, tok, served, backend)."""
    if (config_file := select_polystrata_config(model_input)) is not None:
        asset, cfg_path, derived, ctx, tok, resolved_served, exe_dir, explicit_backend = _resolve_existing_json(
            installation, config_file, out_dir, context_size, system=system, served_model=served_model,
            default_asset_dir=model_input if model_input.is_dir() else None,
            include_vision=include_vision, managed_log_path=managed_log_path, min_context=min_context,
        )
        return (
            asset, cfg_path, derived, ctx, tok, resolved_served,
            select_polystrata_backend(installation, system, engine_dir=exe_dir, explicit_backend=explicit_backend),
        )
    if model_input.is_file():
        suffix = model_input.suffix.lower()
        if suffix == ".gguf":
            metadata = _check_gguf_arch(model_input)
            if metadata.get("general.architecture") == "qwen4exp":
                raise PreparationError("polystrata_config_required")
            root = Path(installation["working_directory"])
            poly_exe = find_polystrata_engine_binaries(root, platform_system=system).get("poly")
            if poly_exe is None:
                raise PreparationError("local_engine_polystrata_engine_missing")
            backend = select_polystrata_backend(installation, system, engine_dir=poly_exe.parent)
            resolved_context = context_size or raise_context_for_target(8192, min_context, model_input)
            resolved_served = served_model or metadata.get("general.name") or model_input.stem
            tok_dir = _discover_tokenizer_dir(installation, model_input)
            lib_dirs = discover_polystrata_lib_dirs(installation, poly_exe, system=system, backend=backend)
            derived: dict = {
                "exe": str(poly_exe),
                "args": ["--model", str(model_input), "--max-context", str(resolved_context)],
                "cwd": str(root),
                "model_name": resolved_served,
                "port": port,
                **({"log": str(managed_log_path)} if managed_log_path is not None else {}),
                **({"tokenizer": str(tok_dir)} if tok_dir is not None else {}),
                **({"lib_dirs": lib_dirs} if lib_dirs else {}),
                **({"backend": "hip"} if backend == "hip" else {}),
            }
            return model_input, out_dir / "strata-candidate.json", derived, resolved_context, tok_dir, resolved_served, backend
        if suffix == ".strata":
            raise PreparationError("polystrata_config_required")
        raise PreparationError("polystrata_model_unsupported")
    raise PreparationError("polystrata_config_required" if model_input.is_dir() else "polystrata_model_unsupported")


def select_polystrata_backend(
    installation: dict, system: str, *, engine_dir: Path | None = None, explicit_backend: str | None = None
) -> str:
    """Pick the backend for a PolyStrata candidate from platform, BUILD.json, or host GPUs."""
    if system == "Darwin":
        return "metal"
    if explicit_backend in ("cuda", "hip", "cpu"):
        return explicit_backend
    root = Path(installation["working_directory"])
    if engine_dir is None:
        binaries = find_polystrata_engine_binaries(root, platform_system=system)
        chosen = binaries.get("poly") or binaries.get("strata")
        engine_dir = chosen.parent if chosen is not None else None
    if (declared := read_build_backend(root, engine_dir=engine_dir)) in ("cuda", "hip", "cpu"):
        return declared
    from inferyard.platforms.device_gpu import detect_gpus

    gpu = detect_gpus(system)
    if gpu.get("status") == "observed":
        vendors = {str(d.get("vendor") or "").lower() for d in gpu.get("devices") or () if isinstance(d, dict)}
        if "nvidia" in vendors:
            return "cuda"
        if "amd" in vendors:
            return "hip"
    return "cpu"
