"""Prepare unbound platform candidates using the frozen, existing platform recipes."""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.config.bundle import require_review
from inferyard.config.community_recipes import (
    CommunityConfigSpec as CommunityConfigSpec,
    PlatformCandidateInputs as PlatformCandidateInputs,
    apply_recipe as apply_recipe,
    build_community_config as build_community_config,
    build_macos_config as build_macos_config,
    build_windows_config as build_windows_config,
)
from inferyard.config.community_workspace import (
    libraries, model_template, resolve_candidate_inputs, sync_workspace_bundle_path,
)
from inferyard.config.loader import cache_bundle_document, load_local_bundle_cached, verify_rendered_config
from inferyard.config.local_engines.binding import describe_legacy
from inferyard.config.local_engines.candidate_batch import resolve_bundle_max_tokens
from inferyard.config.toml_writer import render
from inferyard.contracts.validation import validate_document
from inferyard.provisioning.preparation_io import (
    NewDirectory, PreparationError, asset_identity as hash_file, base_details, finish,
    new_path, read_json, require_platform, sha256, stat_identity,
)
from inferyard.provisioning.runtime_profiles import (
    LLAMA_SERVER_VERSION_PATTERN, RELEASE, VERSION_PATTERN, resolve_llama_server_release,
)
from inferyard.provisioning.runtime_verification import query_version, verify_receipt

if TYPE_CHECKING:
    from inferyard.application.types import CommandRequest
    from inferyard.contracts.json_digest import JSONRecord
    from inferyard.contracts.validation import Document
    from inferyard.platforms.identity import FileIdentity


@dataclass(frozen=True)
class _BundleResolution:
    bundle_file: Path
    bundle_raw: bytes | None
    bundle_wrapper: Document | None
    bundle: JSONRecord


@dataclass(frozen=True)
class _PlatformAssets:
    selected: JSONRecord
    engine_path: Path
    manifest_path: Path
    library_map: JSONRecord
    engine_release: str


@dataclass(frozen=True)
class _CandidateWriteContext:
    inputs: tuple[Path | str | None, ...]
    assets: _PlatformAssets
    model: FileIdentity
    engine: FileIdentity
    template_raw: bytes
    template_path: Path
    resolved_bundle_path: Path
    results: Path


def selected_preflight(path, system):
    report = read_json(path)
    if type(report) is not dict:
        raise PreparationError("invalid_input")
    if "details" in report:
        report = report["details"]
    if type(report) is not dict or type(report.get("hardware")) is not dict or report["hardware"].get("platform") != system:
        raise PreparationError("device_preflight_blocked")
    recommendation = report.get("recommendation")
    if type(recommendation) is not dict or recommendation.get("status") != "recommended":
        raise PreparationError("device_preflight_blocked")
    selected = recommendation.get("selected")
    if type(selected) is not dict or type(selected.get("model_path")) is not str or not selected["model_path"]:
        raise PreparationError("invalid_input")
    if any(type(selected.get(k)) is not int or selected[k] <= 0 for k in ("threads", "context_size", "min_available_memory_bytes", "min_disk_bytes")):
        raise PreparationError("invalid_input")
    if selected.get("mode") not in (("cpu", "metal") if system == "Darwin" else ("cpu", "cuda")):
        raise PreparationError("device_preflight_blocked")
    if selected["mode"] == "cuda" and (type(selected.get("gpu_index")) is not int or selected["gpu_index"] < 0):
        raise PreparationError("invalid_input")
    return selected


def _recommend_model(model_path, results):
    from inferyard.platforms.device_preflight import (
        discover_models, existing_ancestor, hardware_snapshot, recommend,
    )

    return recommend(hardware_snapshot(existing_ancestor(results)), discover_models([], model_path))


def fresh_macos(selected, results):
    fresh = _recommend_model(selected["model_path"], results)
    if fresh["status"] != "recommended":
        raise PreparationError("device_preflight_blocked")
    current = fresh["selected"]
    if current["mode"] != selected["mode"]:
        raise PreparationError("device_selection_changed_repeat_device_check")
    return current


def resolve_max_tokens(bundle: JSONRecord, context_size: int, reasoning_mode: str = "on") -> int:
    return resolve_bundle_max_tokens(bundle, context_size, explicit_max_tokens=None, resolved_mode=reasoning_mode)


def _direct_model_selection(model_path: Path, results: Path, system: str) -> dict:
    rec = _recommend_model(model_path, results)
    if rec["status"] != "recommended":
        raise PreparationError(rec.get("reason") or "device_preflight_blocked")
    selected = rec["selected"]
    if selected.get("mode") not in (("cpu", "metal") if system == "Darwin" else ("cpu", "cuda")):
        raise PreparationError("device_preflight_blocked")
    return selected


def _validate_platform_inputs(request: CommandRequest, system: str) -> None:
    darwin_invalid = system == "Darwin" and (request.engine_path is None or request.runtime_receipt is not None)
    windows_invalid = system == "Windows" and (request.runtime_receipt is None or request.engine_path is not None)
    if darwin_invalid or windows_invalid:
        raise PreparationError("invalid_input")


def _validate_and_load_bundle(request: CommandRequest, system: str) -> tuple[CommandRequest, bool, _BundleResolution]:
    direct_mode = (
        request.workspace is None and request.preflight is None
        and request.model_path is not None and request.output_root is not None
    )
    if not direct_mode:
        request = resolve_candidate_inputs(request)
    _validate_platform_inputs(request, system)
    bundle_file = request.bundle_path
    bundle_raw = bundle_wrapper = None
    bundle: JSONRecord = {}
    if not bundle_file.is_absolute() and not bundle_file.exists():
        from inferyard.bundles.registry import resolve_bundle_spec_document

        _, bundle_raw, bundle_wrapper, bundle = resolve_bundle_spec_document(str(bundle_file))
    return request, direct_mode, _BundleResolution(bundle_file, bundle_raw, bundle_wrapper, bundle)


def _resolve_platform_assets(
    request: CommandRequest, system: str, direct_mode: bool, selected: JSONRecord, out: Path, results: Path,
) -> _PlatformAssets:
    if system == "Darwin":
        if not direct_mode:
            selected = fresh_macos(selected, results)
        engine_path = request.engine_path.resolve(strict=True)
        library_map = libraries(engine_path, ("*.dylib",))
        if len(library_map) == 1 or (selected["mode"] == "metal" and "libggml-metal.dylib" not in library_map):
            raise PreparationError("invalid_library_manifest")
        manifest_path = out / "engine-sha256.json"
        engine_release = resolve_llama_server_release(query_version(engine_path, LLAMA_SERVER_VERSION_PATTERN))
        return _PlatformAssets(selected, engine_path, manifest_path, library_map, engine_release)
    profile, engine_path, manifest_path = verify_receipt(request.runtime_receipt, mode=selected["mode"])
    query_version(engine_path, VERSION_PATTERN)
    return _PlatformAssets(selected, engine_path, manifest_path, profile["libraries"], RELEASE)


def _adjust_context_size(
    selected: JSONRecord, bundle: JSONRecord, metadata: JSONRecord, reasoning_mode: str,
) -> JSONRecord:
    from inferyard.config.local_engines.candidate_batch import MAX_GENERATION_TOKENS, bundle_target_max_tokens

    target_tokens = min(bundle_target_max_tokens(bundle, reasoning_mode), MAX_GENERATION_TOKENS)
    if target_tokens <= selected["context_size"]:
        return selected
    arch = metadata.get("general.architecture")
    raw_ctx = metadata.get(f"{arch}.context_length") if isinstance(arch, str) else None
    model_ctx = raw_ctx if type(raw_ctx) is int and raw_ctx > 0 else None
    raised = max(selected["context_size"], min(target_tokens, model_ctx)) if model_ctx is not None else target_tokens
    return {**selected, "context_size": raised}


def _build_platform_config(
    request: CommandRequest,
    system: str,
    inputs: PlatformCandidateInputs,
    assets: _PlatformAssets,
    bundle_res: _BundleResolution,
) -> JSONRecord:
    if system == "Darwin":
        from inferyard.platforms.identity import environment_snapshot

        config = build_macos_config(
            inputs, manifest_path=assets.manifest_path, release=assets.engine_release, environment=environment_snapshot(),
        )
    else:
        config = build_windows_config(
            inputs, receipt={"release": RELEASE, "runtime_library_manifest": str(assets.manifest_path)},
        )
    if request.benchmark_profile == "context-speed":
        from inferyard.config.context_speed_plan import experiment_for

        apply_recipe(config, inputs.metadata, request.context_size)
        experiment_for(config, bundle_res.bundle_wrapper or bundle_res.bundle)
    else:
        from inferyard.config.local_engines.candidate_batch import default_bundle_timeout_seconds

        execution = config["execution"]
        assert isinstance(execution, dict)
        execution["timeout_seconds"] = default_bundle_timeout_seconds(bundle_res.bundle, inputs.reasoning_mode)
    return config


def _write_candidate_directory(
    request: CommandRequest,
    system: str,
    config: JSONRecord,
    bundle_res: _BundleResolution,
    ctx: _CandidateWriteContext,
) -> JSONRecord:
    validate_document("config", config)
    try:
        content = render(config)
    except ValueError:
        raise PreparationError("serialization_mismatch", 4) from None
    output = NewDirectory(request.out, (*ctx.inputs, ctx.model.path))
    if bundle_res.bundle_raw is not None:
        written_bundle = output.write(f"{bundle_res.bundle['bundle_id']}.json", bundle_res.bundle_raw)
        if bundle_res.bundle_wrapper is not None:
            cache_bundle_document(written_bundle, str(bundle_res.bundle["version"]), bundle_res.bundle_wrapper)
    output.write("chat-template.jinja", ctx.template_raw)
    if hash_file(ctx.template_path).sha256 != sha256(ctx.template_raw):
        raise PreparationError("serialization_mismatch", 4)
    if system == "Darwin":
        output.json("engine-sha256.json", ctx.assets.library_map)
    candidate = output.write("candidate.toml", content.encode())
    if not verify_rendered_config(candidate, content, config):
        raise PreparationError("serialization_mismatch", 4)
    details: JSONRecord = {
        **base_details(output.path),
        "candidate": str(candidate),
        "template": str(ctx.template_path),
        "runtime_library_manifest": str(ctx.assets.manifest_path),
        "bundle": str(ctx.resolved_bundle_path),
        "results": str(ctx.results),
        "model": ctx.model.path,
        "engine_sha256": ctx.engine.sha256,
        "mode": ctx.assets.selected["mode"],
        "preparation": str(output.path / "preparation.json"),
        "description": describe_legacy(config),
        **({"device_preflight": str(request.preflight.resolve())} if request.preflight is not None else {}),
    }
    return finish(output, "preparation.json", "config_candidate.v1", details)


def _resolve_selected_and_bundle(
    request: CommandRequest,
    system: str,
    direct_mode: bool,
    results: Path,
    bundle_res: _BundleResolution,
) -> tuple[JSONRecord, _BundleResolution]:
    selected = (
        _direct_model_selection(request.model_path.resolve(strict=True), results, system)
        if direct_mode else selected_preflight(request.preflight, system)
    )
    if bundle_res.bundle_wrapper is not None:
        require_review(bundle_res.bundle_wrapper)
        return selected, bundle_res
    sync_workspace_bundle_path(bundle_res.bundle_file)
    bundle_wrapper, bundle = load_local_bundle_cached(bundle_res.bundle_file)
    return selected, _BundleResolution(bundle_res.bundle_file, None, bundle_wrapper, bundle)


def _resolve_reasoning_mode(request: CommandRequest) -> str:
    default_mode = "off" if request.benchmark_profile == "context-speed" else "on"
    reasoning_mode = getattr(request, "reasoning_mode", None) or default_mode
    if reasoning_mode not in ("off", "on") or (request.benchmark_profile == "context-speed" and reasoning_mode == "on"):
        raise PreparationError("invalid_input")
    return reasoning_mode


def create(request: CommandRequest) -> JSONRecord:
    system, _ = require_platform(("Darwin", "arm64"), ("Windows", "x64"))
    request, direct_mode, bundle_res = _validate_and_load_bundle(request, system)
    inputs = (
        request.preflight, bundle_res.bundle_file if bundle_res.bundle_raw is None else None,
        request.engine_path, request.runtime_receipt, request.model_source_record,
    )
    out = new_path(request.out, inputs)
    results = request.output_root.resolve()
    if results.is_relative_to(out) or results.is_relative_to(Path(__file__).resolve().parents[1]) or (results.exists() and not results.is_dir()):
        raise PreparationError("invalid_input")
    selected, bundle_res = _resolve_selected_and_bundle(request, system, direct_mode, results, bundle_res)
    assets = _resolve_platform_assets(request, system, direct_mode, selected, out, results)
    engine, model = hash_file(assets.engine_path), stat_identity(Path(assets.selected["model_path"]))
    new_path(request.out, (*inputs, model.path))
    metadata, template_raw = model_template(model.path)
    template_path = out / "chat-template.jinja"
    from inferyard.provisioning.model_source import source_declaration

    repo, revision = source_declaration(
        request.model_source_record, model, repo=request.model_repo, revision=request.model_revision
    )
    reasoning_mode = _resolve_reasoning_mode(request)
    selected = (
        _adjust_context_size(assets.selected, bundle_res.bundle, metadata, reasoning_mode)
        if request.benchmark_profile != "context-speed" else assets.selected
    )
    max_tokens = resolve_max_tokens(bundle_res.bundle, selected["context_size"], reasoning_mode=reasoning_mode)
    resolved_bundle_path = (
        out / f"{bundle_res.bundle['bundle_id']}.json" if bundle_res.bundle_raw is not None else bundle_res.bundle_file.resolve()
    )
    cand_inputs = PlatformCandidateInputs(
        selected=selected, model=model, metadata=metadata, template=template_raw.decode(),
        template_path=template_path, engine=engine, bundle_path=resolved_bundle_path,
        bundle_version=str(bundle_res.bundle["version"]), results=results, repo=repo,
        revision=revision, port=request.port, max_tokens=max_tokens, reasoning_mode=reasoning_mode,
    )
    config = _build_platform_config(request, system, cand_inputs, assets, bundle_res)
    ctx = _CandidateWriteContext(
        inputs=inputs, assets=assets, model=model, engine=engine, template_raw=template_raw,
        template_path=template_path, resolved_bundle_path=resolved_bundle_path, results=results,
    )
    return _write_candidate_directory(request, system, config, bundle_res, ctx)
