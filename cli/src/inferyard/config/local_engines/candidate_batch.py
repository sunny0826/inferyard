"""Shared engine resolution, hardware backend detection, and description projection for candidates."""

from __future__ import annotations

from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.bundles.registry import effective_execution_hints
from inferyard.config.bundle import require_review
from inferyard.config.community_workspace import model_template, sync_workspace_bundle_path
from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES
from inferyard.errors import PreflightError
from inferyard.platforms.gguf_metadata import read_metadata
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.platforms.local_engines.installation import freeze_installation, read_installation
from inferyard.platforms.model_assets import read_directory_config_summary
from inferyard.provisioning.preparation_io import PreparationError, new_path, read_json
from inferyard.provisioning.runtime_verification import verify_receipt

from .launch import darwin_confirmed_no_metal, description as launch_description

if TYPE_CHECKING:
    from inferyard.application.types import CommandRequest
    from inferyard.contracts.json_digest import JSONRecord
    from inferyard.contracts.validation import Document

type _BundleTarget = tuple[Path, JSONRecord, Path, bytes | None, Document]

DEFAULT_CONTEXT_SIZE = 8192
MAX_GENERATION_TOKENS = 32768


def validate_port(port: int | None) -> int:
    resolved = 48857 if port is None else port
    if type(resolved) is not int or not 1 <= resolved <= 65535:
        raise PreparationError("invalid_input")
    return resolved


def model_kind(model: Path) -> str:
    try:
        if model.is_dir():
            return "directory"
        if model.is_file() and model.suffix.lower() in (".gguf", ".strata"):
            return model.suffix.lower()[1:]
    except OSError as exc:
        raise PreparationError("local_engine_model_unreadable") from exc
    raise PreparationError("local_engine_model_unreadable")


def read_model_context_length(model: Path) -> int | None:
    """Return declared training context length for a GGUF file or HF directory if available."""
    try:
        if model.is_file() and model.suffix.lower() == ".gguf":
            metadata = read_metadata(model)
            arch = metadata.get("general.architecture")
            value = metadata.get(f"{arch}.context_length") if isinstance(arch, str) else None
            return value if type(value) is int and value > 0 else None
        if model.is_dir() and (cfg := model / "config.json").is_file():
            _, context_length = read_directory_config_summary(cfg)
            return context_length if type(context_length) is int and context_length > 0 else None
    except (OSError, ValueError, UnicodeError):
        return None
    return None


def bundle_has_svg(bundle: dict) -> bool:
    return any(case.get("category") == "svg" for case in bundle.get("cases", ()))


def bundle_target_max_tokens(bundle: dict, resolved_mode: str | None) -> int:
    hints, has_svg = effective_execution_hints(bundle), bundle_has_svg(bundle)
    if resolved_mode == "on":
        return hints.get("reasoning_max_tokens") or (MAX_GENERATION_TOKENS if has_svg else 4096)
    return hints.get("default_max_tokens") or (DEFAULT_CONTEXT_SIZE if has_svg else 512)


def resolve_bundle_max_tokens(
    bundle: dict, context: int, *, explicit_max_tokens: int | None, resolved_mode: str | None
) -> int:
    if explicit_max_tokens is not None:
        return explicit_max_tokens
    return min(bundle_target_max_tokens(bundle, resolved_mode), max(1, context - min(256, context // 2)), MAX_GENERATION_TOKENS)


def batch_target_max_tokens(targets: list[tuple[Path, dict, Path, bytes | None, object]], resolved_mode: str | None) -> int:
    return max((min(bundle_target_max_tokens(bundle, resolved_mode), MAX_GENERATION_TOKENS) for _, bundle, _, _, _ in targets), default=0)


def raise_context_for_target(base_ctx: int, target_tokens: int | None, model_path: Path) -> int:
    """Raise base_ctx up to target_tokens when needed, clamped by model context_length if known."""
    if target_tokens is None or target_tokens <= base_ctx:
        return base_ctx
    needed = min(target_tokens, MAX_GENERATION_TOKENS)
    model_ctx = read_model_context_length(model_path)
    return max(base_ctx, min(needed, model_ctx)) if type(model_ctx) is int and model_ctx > 0 else needed


def reasoning_modes(family: str, raw_mode: str | None, model_input: Path) -> tuple[str | None, str | None]:
    if family not in STRATA_SERVER_FAMILIES:
        mode = raw_mode or "on"
        return mode, mode
    inherited = None
    if raw_mode is None:
        from .strata_qwen4 import qwen4_prepared_reasoning_mode

        inherited = qwen4_prepared_reasoning_mode(model_input)
    return raw_mode or (None if inherited is not None else "on"), raw_mode or inherited or "on"


def default_batch_context(
    targets: list[tuple[Path, dict, Path, bytes | None, object]], resolved_mode: str | None, model_path: Path
) -> int:
    return raise_context_for_target(DEFAULT_CONTEXT_SIZE, batch_target_max_tokens(targets, resolved_mode), model_path)


def default_bundle_timeout_seconds(bundle: dict, resolved_mode: str | None) -> int:
    return 1200 if resolved_mode == "on" and bundle_has_svg(bundle) else 600


def _read_template_file(path: Path) -> bytes | None:
    if path.suffix == ".json":
        value = read_json(path).get("chat_template")
        return value.encode("utf-8") if isinstance(value, str) and value.strip() else None
    raw = path.read_bytes()
    return raw if raw.strip() else None


def _read_dir_template(directory: Path) -> bytes | None:
    for name in ("tokenizer_config.json", "chat_template.jinja"):
        if (cand := directory / name).is_file() and (found := _read_template_file(cand)) is not None:
            return found
    return None


def read_model_template(model: Path, *, fallback_tokenizer: Path | None = None) -> tuple[str, bytes]:
    if model.is_file() and model.suffix.lower() == ".gguf":
        metadata, raw = model_template(model)
        return metadata.get("general.name") or model.stem, raw
    search_dirs: list[Path] = [model, model / "tokenizer"]
    if fallback_tokenizer is not None:
        if fallback_tokenizer.is_file():
            if (found := _read_template_file(fallback_tokenizer)) is not None:
                return model.name, found
        else:
            search_dirs.append(fallback_tokenizer)
    for directory in search_dirs:
        if directory.is_dir() and (found := _read_dir_template(directory)) is not None:
            return model.name, found
    raise PreparationError("local_engine_chat_template_unavailable")


def _llama_cpp_bundled_backends(exe_path: Path | None, system: str) -> set[str] | None:
    if exe_path is None:
        return None
    if system == "Darwin":
        libs = [p.name.lower() for p in exe_path.parent.glob("libggml*.dylib")]
        return ({"metal"} if "libggml-metal.dylib" in libs else set()) if libs else None
    if system == "Windows":
        libs = [p.name.lower() for p in exe_path.parent.glob("*ggml*.dll")]
    else:
        dirs = [exe_path.parent, *([exe_path.parent.parent / "lib"] if exe_path.parent.name == "bin" else [])]
        libs = [p.name.lower() for d in dirs if d.is_dir() for p in d.glob("libggml*.so*")]
    if not libs:
        return None
    return {b for b, pats in (("cuda", ("cuda",)), ("hip", ("hip", "rocm"))) if any(p in name for name in libs for p in pats)}


def default_llama_cpp_backend(exe_path: Path | None, system: str) -> str:
    bundled = _llama_cpp_bundled_backends(exe_path, system)
    if system == "Darwin":
        return "cpu" if ((bundled is not None and "metal" not in bundled) or (exe_path is not None and darwin_confirmed_no_metal())) else "metal"
    from inferyard.platforms.device_gpu import amd_linux_snapshot, amd_windows_snapshot
    from inferyard.platforms.device_preflight import nvidia_snapshot

    if (bundled is None or "cuda" in bundled) and nvidia_snapshot().get("status") == "observed":
        return "cuda"
    amd = amd_windows_snapshot() if system == "Windows" else amd_linux_snapshot()
    return "hip" if (bundled is None or "hip" in bundled) and amd.get("status") == "observed" else "cpu"


def resolve_engine_source(request) -> tuple[dict, dict, str | None, Path]:
    """Resolve installation declaration and frozen runtime from --installation, --engine, or --runtime-receipt."""
    try:
        if request.installation is not None:
            inst_file = request.installation / "installation.json" if request.installation.is_dir() else request.installation
            installation = read_installation(inst_file)
            return installation, freeze_installation(installation), None, inst_file
        if request.runtime_receipt is not None:
            profile, exe_path, _ = verify_receipt(request.runtime_receipt)
            installation = build_installation("llama-cpp", exe_path)
            return installation, freeze_installation(installation), profile["mode"], request.runtime_receipt
        if request.engine_path is not None:
            exe_path = request.engine_path.resolve(strict=True)
            installation = build_installation("llama-cpp", exe_path)
            return installation, freeze_installation(installation), None, exe_path
    except PreflightError as exc:
        raise PreparationError(str(exc)) from exc
    raise PreparationError("invalid_input")


def _resolve_bundle_target(
    bundle_path: Path, raw_out: Path, engine_locator: Path, model_path: Path
) -> tuple[str, _BundleTarget]:
    from inferyard.config.loader import load_local_bundle_cached

    if not bundle_path.is_absolute() and not bundle_path.exists():
        from inferyard.bundles.registry import resolve_bundle_spec_document

        reg_name, bundle_raw, bundle_wrapper, bundle_doc = resolve_bundle_spec_document(
            str(bundle_path)
        )
        out = new_path(raw_out, (engine_locator, model_path))
        resolved_bundle = out / f"{bundle_doc['bundle_id']}.json"
        require_review(bundle_wrapper)
        return f"registered:{reg_name}", (resolved_bundle, bundle_doc, out, bundle_raw, bundle_wrapper)
    out = new_path(raw_out, (engine_locator, model_path, bundle_path))
    sync_workspace_bundle_path(bundle_path)
    resolved_bundle = bundle_path.resolve()
    bundle_wrapper, bundle_doc = load_local_bundle_cached(bundle_path)
    return str(resolved_bundle), (resolved_bundle, bundle_doc, out, None, bundle_wrapper)


def _requested_target_pairs(request: CommandRequest) -> list[tuple[Path, Path]]:
    raw_bundles = getattr(request, "bundle_paths", None)
    raw_outs = getattr(request, "out_paths", None)
    bundles = list(raw_bundles or ([request.bundle_path] if request.bundle_path else []))
    outs = list(raw_outs or ([request.out] if request.out else []))
    if not bundles or len(bundles) != len(outs):
        raise PreparationError("invalid_input")
    pairs: list[tuple[Path, Path]] = []
    for bundle_path, raw_out in zip(bundles, outs, strict=True):
        if bundle_path is None or raw_out is None:
            raise PreparationError("invalid_input")
        pairs.append((bundle_path, raw_out))
    return pairs


def extract_bundle_targets(
    request: CommandRequest, engine_locator: Path, model_path: Path, results: Path
) -> list[_BundleTarget]:
    resolved_outs: set[Path] = set()
    seen_bundles: set[str] = set()
    targets: list[_BundleTarget] = []
    for bundle_path, raw_out in _requested_target_pairs(request):
        bundle_key, target = _resolve_bundle_target(bundle_path, raw_out, engine_locator, model_path)
        out = target[2]
        if out in resolved_outs:
            raise PreparationError("output_exists")
        if results.is_relative_to(out) or bundle_key in seen_bundles:
            raise PreparationError("invalid_input")
        resolved_outs.add(out)
        seen_bundles.add(bundle_key)
        targets.append(target)
    return targets


def build_candidate_description(config: dict, runtime: dict, declaration_sha256: str) -> dict:
    model, engine = config["model"], config["engine"]
    return {
        "schema_version": 3,
        "definition": "local-engine-description.v2",
        "family": engine["family"],
        "launch": launch_description(config, runtime["installation"]),
        "assets": {
            "installation": {
                "path": engine["installation_path"], "sha256": engine["installation_sha256"],
                "declaration_sha256": declaration_sha256,
            },
            "model": {"path": model["local_path"], "kind": model["kind"]},
            "template": {"path": model["template_path"], "sha256": model["template_sha256"]},
        },
        "generation": config["generation"],
        "conditions": config["conditions"],
        "safety": config["safety"],
        "endpoint": config["endpoint"],
        "bound": "binding_path" in config["endpoint"],
        "effective_parameters": None,
        "effective_template": None,
        "effective_unknown_reason": "requires_live_engine_observation",
        "model_requests_sent": 0,
    }
