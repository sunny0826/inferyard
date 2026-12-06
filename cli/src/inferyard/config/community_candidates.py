"""Prepare unbound platform candidates using the frozen, existing platform recipes."""

from pathlib import Path

from inferyard.config.bundle import require_review
from inferyard.config.community_assets import libraries, model_template
from inferyard.config.loader import (
    cache_bundle_document,
    load_local_bundle_cached,
    verify_rendered_config,
)
from inferyard.provisioning.preparation_io import (
    NewDirectory,
    PreparationError,
    asset_identity as hash_file,
    base_details,
    finish,
    new_path,
    read_json,
    require_platform,
    sha256,
    stat_identity,
)
from inferyard.config.toml_writer import render
from inferyard.contracts.validation import validate_document
from inferyard.provisioning.runtime_profiles import (
    LLAMA_SERVER_VERSION_PATTERN,
    RELEASE,
    VERSION_PATTERN,
    resolve_llama_server_release,
)
from inferyard.provisioning.runtime_verification import query_version, verify_receipt


def selected_preflight(path, system):
    report = read_json(path)
    if type(report) is not dict:
        raise PreparationError("invalid_input")
    if "details" in report:
        report = report["details"]
    if (
        type(report) is not dict
        or type(report.get("hardware")) is not dict
        or report["hardware"].get("platform") != system
    ):
        raise PreparationError("device_preflight_blocked")
    recommendation = report.get("recommendation")
    if type(recommendation) is not dict or recommendation.get("status") != "recommended":
        raise PreparationError("device_preflight_blocked")
    selected = recommendation.get("selected")
    if (
        type(selected) is not dict
        or type(selected.get("model_path")) is not str
        or not selected["model_path"]
    ):
        raise PreparationError("invalid_input")
    for key in ("threads", "context_size", "min_available_memory_bytes", "min_disk_bytes"):
        if type(selected.get(key)) is not int or selected[key] <= 0:
            raise PreparationError("invalid_input")
    allowed = ("cpu", "metal") if system == "Darwin" else ("cpu", "cuda")
    if selected.get("mode") not in allowed:
        raise PreparationError("device_preflight_blocked")
    if selected["mode"] == "cuda" and (
        type(selected.get("gpu_index")) is not int or selected["gpu_index"] < 0
    ):
        raise PreparationError("invalid_input")
    return selected


def fresh_macos(selected, results):
    from inferyard.platforms.device_preflight import (
        existing_ancestor,
        discover_models,
        hardware_snapshot,
        recommend,
    )

    hardware = hardware_snapshot(existing_ancestor(results))
    fresh = recommend(hardware, discover_models([], selected["model_path"]))
    if fresh["status"] != "recommended":
        raise PreparationError("device_preflight_blocked")
    current = fresh["selected"]
    if current["mode"] != selected["mode"]:
        raise PreparationError("device_selection_changed_repeat_device_check")
    return current


def resolve_max_tokens(bundle: dict, context_size: int, reasoning_mode: str = "off") -> int:
    from inferyard.bundles.registry import effective_execution_hints

    hints = effective_execution_hints(bundle)
    has_svg = any(case.get("category") == "svg" for case in bundle.get("cases", ()))
    if reasoning_mode == "on":
        default_tokens = hints.get("reasoning_max_tokens") or (32768 if has_svg else 4096)
    else:
        default_tokens = hints.get("default_max_tokens") or (8192 if has_svg else 512)
    headroom = min(256, context_size // 2)
    return min(default_tokens, max(1, context_size - headroom), 32768)


def _direct_model_selection(model_path: Path, results: Path, system: str) -> dict:
    from inferyard.platforms.device_preflight import (
        discover_models,
        existing_ancestor,
        hardware_snapshot,
        recommend,
    )

    hardware = hardware_snapshot(existing_ancestor(results))
    rec = recommend(hardware, discover_models([], model_path))
    if rec["status"] != "recommended":
        raise PreparationError(rec.get("reason") or "device_preflight_blocked")
    selected = rec["selected"]
    allowed = ("cpu", "metal") if system == "Darwin" else ("cpu", "cuda")
    if selected.get("mode") not in allowed:
        raise PreparationError("device_preflight_blocked")
    return selected


def create(request):
    from inferyard.config.workspace_inputs import resolve_candidate_inputs

    system, _ = require_platform(("Darwin", "arm64"), ("Windows", "x64"))
    direct_mode = (
        request.workspace is None
        and request.preflight is None
        and request.model_path is not None
        and request.output_root is not None
    )
    if not direct_mode:
        request = resolve_candidate_inputs(request)
    if (
        system == "Darwin" and (request.engine_path is None or request.runtime_receipt is not None)
    ) or (
        system == "Windows" and (request.runtime_receipt is None or request.engine_path is not None)
    ):
        raise PreparationError("invalid_input")
    bundle_file = request.bundle_path
    bundle_raw = None
    bundle_wrapper = None
    if not bundle_file.is_absolute() and not bundle_file.exists():
        from inferyard.bundles.registry import resolve_bundle_spec_document

        _, bundle_raw, bundle_wrapper, bundle = resolve_bundle_spec_document(str(bundle_file))
    else:
        bundle_wrapper = None
    inputs = (
        request.preflight,
        bundle_file if bundle_raw is None else None,
        request.engine_path,
        request.runtime_receipt,
        request.model_source_record,
    )
    out = new_path(request.out, inputs)
    results = request.output_root.resolve()
    if results.is_relative_to(out) or results.is_relative_to(Path(__file__).resolve().parents[1]):
        raise PreparationError("invalid_input")
    if results.exists() and not results.is_dir():
        raise PreparationError("invalid_input")
    if direct_mode:
        selected = _direct_model_selection(request.model_path.resolve(strict=True), results, system)
    else:
        selected = selected_preflight(request.preflight, system)
    if bundle_wrapper is not None:
        require_review(bundle_wrapper)
    else:
        bundle_wrapper, bundle = load_local_bundle_cached(bundle_file)
    if system == "Darwin":
        if not direct_mode:
            selected = fresh_macos(selected, results)
        engine_path = request.engine_path.resolve(strict=True)
        library_map = libraries(engine_path, ("*.dylib",))
        if len(library_map) == 1 or (
            selected["mode"] == "metal" and "libggml-metal.dylib" not in library_map
        ):
            raise PreparationError("invalid_library_manifest")
        manifest_path = out / "engine-sha256.json"
        version = query_version(engine_path, LLAMA_SERVER_VERSION_PATTERN)
        engine_release = resolve_llama_server_release(version)
    else:
        profile, engine_path, manifest_path = verify_receipt(
            request.runtime_receipt, mode=selected["mode"]
        )
        library_map = profile["libraries"]
        query_version(engine_path, VERSION_PATTERN)
        engine_release = RELEASE
    engine = hash_file(engine_path)
    model = stat_identity(Path(selected["model_path"]))
    new_path(request.out, (*inputs, model.path))
    metadata, template_raw = model_template(model.path)
    template_path = out / "chat-template.jinja"
    from inferyard.provisioning.model_source import source_declaration

    repo, revision = source_declaration(
        request.model_source_record, model, repo=request.model_repo, revision=request.model_revision
    )
    reasoning_mode = getattr(request, "reasoning_mode", None) or "off"
    if reasoning_mode not in ("off", "on"):
        raise PreparationError("invalid_input")
    if request.benchmark_profile == "context-speed" and reasoning_mode == "on":
        raise PreparationError("invalid_input")
    if request.benchmark_profile != "context-speed":
        from inferyard.config.local_engines.candidate_batch import (
            MAX_GENERATION_TOKENS,
            bundle_target_max_tokens,
        )

        target_tokens = min(bundle_target_max_tokens(bundle, reasoning_mode), MAX_GENERATION_TOKENS)
        if target_tokens > selected["context_size"]:
            arch = metadata.get("general.architecture")
            raw_ctx = metadata.get(f"{arch}.context_length") if isinstance(arch, str) else None
            model_ctx = raw_ctx if type(raw_ctx) is int and raw_ctx > 0 else None
            raised = (
                max(selected["context_size"], min(target_tokens, model_ctx))
                if model_ctx is not None
                else target_tokens
            )
            selected = {**selected, "context_size": raised}
    max_tokens = resolve_max_tokens(bundle, selected["context_size"], reasoning_mode=reasoning_mode)
    resolved_bundle_path = (
        (out / f"{bundle['bundle_id']}.json") if bundle_raw is not None else bundle_file.resolve()
    )
    shared = dict(
        repo=repo,
        revision=revision,
        port=request.port,
        max_tokens=max_tokens,
        reasoning_mode=reasoning_mode,
    )
    if system == "Darwin":
        from inferyard.config.community_candidates_macos import build_config
        from inferyard.platforms.identity import environment_snapshot

        config = build_config(
            selected,
            model,
            metadata,
            template_raw.decode(),
            template_path,
            manifest_path,
            engine,
            engine_release,
            resolved_bundle_path,
            bundle["version"],
            results,
            environment_snapshot(),
            **shared,
        )
    else:
        from inferyard.config.community_candidates_windows import build_config

        receipt = {"release": RELEASE, "runtime_library_manifest": str(manifest_path)}
        config = build_config(
            selected,
            model,
            metadata,
            template_raw.decode(),
            template_path,
            engine,
            receipt,
            resolved_bundle_path,
            bundle["version"],
            results,
            **shared,
        )
    if request.benchmark_profile == "context-speed":
        from inferyard.config.context_speed_candidates import apply_recipe

        apply_recipe(config, metadata, request.context_size)
        from inferyard.config.context_speed_plan import experiment_for

        experiment_for(config, bundle_wrapper or bundle)
    else:
        # The bundle's own budget sets the per-request deadline; the 180s default is too short for SVG.
        from inferyard.config.local_engines.candidate_batch import (
            default_bundle_timeout_seconds,
        )

        config["execution"]["timeout_seconds"] = default_bundle_timeout_seconds(
            bundle, reasoning_mode
        )
    validate_document("config", config)
    try:
        content = render(config)
    except ValueError:
        raise PreparationError("serialization_mismatch", 4) from None
    output = NewDirectory(request.out, (*inputs, model.path))
    if bundle_raw is not None:
        written_bundle = output.write(f"{bundle['bundle_id']}.json", bundle_raw)
        if bundle_wrapper is not None:
            cache_bundle_document(written_bundle, str(bundle["version"]), bundle_wrapper)
    output.write("chat-template.jinja", template_raw)
    if hash_file(template_path).sha256 != sha256(template_raw):
        raise PreparationError("serialization_mismatch", 4)
    if system == "Darwin":
        output.json("engine-sha256.json", library_map)
    candidate = output.write("candidate.toml", content.encode())
    if not verify_rendered_config(candidate, content, config):
        raise PreparationError("serialization_mismatch", 4)
    from inferyard.config.local_engines.description_legacy import describe as describe_legacy

    details = {
        **base_details(output.path),
        "candidate": str(candidate),
        "template": str(template_path),
        "runtime_library_manifest": str(manifest_path),
        "bundle": str(resolved_bundle_path),
        "results": str(results),
        "model": model.path,
        "engine_sha256": engine.sha256,
        "mode": selected["mode"],
        "preparation": str(output.path / "preparation.json"),
        "description": describe_legacy(config),
    }
    if request.preflight is not None:
        details["device_preflight"] = str(request.preflight.resolve())
    return finish(output, "preparation.json", "config_candidate.v1", details)
