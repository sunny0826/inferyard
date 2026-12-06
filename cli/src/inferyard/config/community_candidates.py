"""Prepare unbound platform candidates using the frozen, existing platform recipes."""

from copy import deepcopy
from pathlib import Path

from inferyard.config.bundle import require_review
from inferyard.config.community_workspace import libraries, model_template, resolve_candidate_inputs
from inferyard.config.loader import cache_bundle_document, load_local_bundle_cached, verify_rendered_config
from inferyard.config.local_engines.binding import describe_legacy
from inferyard.config.local_engines.candidate_batch import resolve_bundle_max_tokens, validate_port
from inferyard.config.toml_writer import render
from inferyard.contracts.context_speed_profile import CASES as _CS_CASES, GENERATION as _CS_GENERATION
from inferyard.contracts.schemas import CONFIG_DEFAULTS
from inferyard.contracts.validation import validate_document
from inferyard.platforms.startup_arguments import replace_arguments
from inferyard.provisioning.preparation_io import (
    NewDirectory, PreparationError, asset_identity as hash_file, base_details, finish,
    new_path, read_json, require_platform, sha256, stat_identity,
)
from inferyard.provisioning.runtime_profiles import (
    LLAMA_SERVER_VERSION_PATTERN, RELEASE, VERSION_PATTERN, resolve_llama_server_release,
)
from inferyard.provisioning.runtime_verification import query_version, verify_receipt

_GGUF_PACKING = {15: "Q4_K_M", 7: "Q8_0", 0: "F32", 1: "F16"}


def build_macos_config(
    current, model, metadata, template, template_path, manifest_path, engine, release,
    bundle_path, bundle_version, results, environment, *,
    repo="local", revision=None, port=48857, max_tokens=512, reasoning_mode="off",
):
    return build_community_config(
        current, model, template, template_path, engine, device_id="LAB-MACOS-001", release=release,
        manifest_path=manifest_path, display_name=metadata.get("general.name") or Path(model.path).stem,
        packing=next((n for n in ("PTQ1_0", "PQ2_0") if n in Path(model.path).name), "GGUF"),
        bundle_path=bundle_path, bundle_version=bundle_version, results=results,
        generation_overrides={"temperature": 0.7, "top_p": 0.8, "top_k": 20, "presence_penalty": 1.5},
        background_load="macOS desktop; recheck actual load before freezing a trial",
        ngl="99" if current["mode"] == "metal" else "0",
        middle_args=["--chat-template-kwargs", '{"enable_thinking":true}' if reasoning_mode == "on" else '{"enable_thinking":false}'],
        service_rss_required=True, environment=environment,
        repo=repo, revision=revision, port=port, max_tokens=max_tokens, reasoning_mode=reasoning_mode,
    )


def build_windows_config(
    selected, model, metadata, template, template_path, engine, receipt,
    bundle_path, bundle_version, results, *,
    repo="local", revision=None, port=48857, max_tokens=512, reasoning_mode="off",
):
    mode = selected["mode"]
    packing = _GGUF_PACKING.get(metadata.get("general.file_type"), "GGUF")
    return build_community_config(
        selected, model, template, template_path, engine,
        device_id="LAB-WINDOWS-GPU-001" if mode == "cuda" else "LAB-WINDOWS-001",
        release=receipt.get("release", receipt.get("engine_release")),
        manifest_path=receipt["runtime_library_manifest"],
        display_name=(metadata.get("general.name") or Path(model.path).stem) + " " + packing,
        packing=packing, bundle_path=bundle_path, bundle_version=bundle_version, results=results,
        generation_overrides={"temperature": 0.0, "top_p": 1.0, "top_k": 0, "presence_penalty": 0.0},
        background_load="Windows desktop, remote display and benchmark operator; existing OS background activity remains; GPU sampling every second",
        ngl="999" if mode == "cuda" else "0",
        middle_args=["--log-verbosity", "4"],
        trailing_args=["--device", "CUDA" + str(selected["gpu_index"])] if mode == "cuda" else [],
        execution_overrides={
            "probe_prompt": "请只用中文回答：中国的首都是哪里？只回答城市名。",
            "warmup_prompt": "请只回答：准备就绪",
        },
        evidence_override={"parameter_evidence": [], "service_evidence": []},
        repo=repo, revision=revision, port=port, max_tokens=max_tokens, reasoning_mode=reasoning_mode,
    )


def apply_recipe(config, metadata, context):
    maximum = metadata.get(str(metadata.get("general.architecture")) + ".context_length")
    if type(context) is not int or context not in _CS_CASES:
        raise PreparationError("context_unsupported")
    if type(maximum) is not int or maximum <= 0:
        raise PreparationError("model_context_unsupported")
    if maximum < context:
        raise PreparationError(
            "model_context_unsupported", details={"requested_context_size": context, "max_context_size": maximum}
        )
    config["conditions"].update(context_size=context, slots=1, cache_policy="disabled")
    config["generation"] = deepcopy(_CS_GENERATION)
    config["execution"].update(repeats=1, concurrency=1, warmup_count=0, order="fixed", require_fresh_process=False)
    config["engine"]["startup_args"] = replace_arguments(
        config["engine"]["startup_args"], {"-c": str(context), "--ctx-size": str(context)}
    )


def build_community_config(
    selected, model, template: str, template_path, engine, *,
    device_id: str, release: str, manifest_path, display_name: str, packing: str,
    bundle_path, bundle_version, results, generation_overrides: dict, background_load: str,
    ngl: str, middle_args: list[str], trailing_args: list[str] = (),
    execution_overrides: dict | None = None, evidence_override: dict | None = None,
    service_rss_required: bool = False, environment: dict | None = None,
    repo="local", revision=None, port=48857, max_tokens=512, reasoning_mode="off",
):
    port = validate_port(port)
    threads, context = selected["threads"], selected["context_size"]
    config = deepcopy(CONFIG_DEFAULTS)
    config.update(
        schema_version=3,
        bundle={"path": str(bundle_path), "version": bundle_version},
        device={"id": device_id, "client_position": "same_host_native"},
        endpoint={"url": f"http://127.0.0.1:{port}", "server_pid": 1, "process_start_ticks": 1},
        engine={
            "adapter": "prism_llama_server_v1",
            "release": release,
            "backend": selected["mode"],
            "binary_path": engine.path,
            "binary_sha256": engine.sha256,
            "runtime_library_manifest": str(manifest_path),
            "startup_args": [
                "-m", model.path, "-ngl", ngl, "-t", str(threads), "-tb", str(threads),
                "-c", str(context), "-np", "1", "--host", "127.0.0.1", "--port", str(port),
                "--reasoning", reasoning_mode, "--jinja", *middle_args,
                "--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "--slots",
                *trailing_args,
            ],
        },
        model={
            "display_name": display_name,
            "repo": repo,
            "revision": revision or "local",
            "local_path": model.path,
            "packing": packing,
            "template_path": str(template_path),
            "template_sha256": sha256(template.encode()),
        },
        generation={
            "max_tokens": max_tokens,
            "seed": 42,
            "seed_support": "supported",
            "reasoning_mode": reasoning_mode,
            "min_p": 0.0,
            "repeat_penalty": 1.0,
            "stop": [],
            **generation_overrides,
        },
        conditions={
            "context_size": context,
            "threads": threads,
            "threads_batch": threads,
            "slots": 1,
            "cache_policy": "disabled",
            "ac_online": True,
            "profile": "unknown",
            "governor": "unknown",
            "epp": "unknown",
            "allow_unknown_environment": True,
            "model_loaded": True,
            "background_load": background_load,
        },
    )
    if execution_overrides:
        config["execution"].update(execution_overrides)
    if evidence_override is not None:
        config["evidence"] = evidence_override
    if service_rss_required:
        config["telemetry"]["service_rss_required"] = True
    if environment is not None:
        for key in ("profile", "macos_power_policy"):
            if environment.get(key) is not None:
                config["conditions"][key] = environment[key]
    config["output"].update(
        root=str(results),
        min_available_memory_bytes=selected["min_available_memory_bytes"],
        min_disk_bytes=selected["min_disk_bytes"],
    )
    return config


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


def resolve_max_tokens(bundle: dict, context_size: int, reasoning_mode: str = "off") -> int:
    return resolve_bundle_max_tokens(bundle, context_size, explicit_max_tokens=None, resolved_mode=reasoning_mode)


def _direct_model_selection(model_path: Path, results: Path, system: str) -> dict:
    rec = _recommend_model(model_path, results)
    if rec["status"] != "recommended":
        raise PreparationError(rec.get("reason") or "device_preflight_blocked")
    selected = rec["selected"]
    if selected.get("mode") not in (("cpu", "metal") if system == "Darwin" else ("cpu", "cuda")):
        raise PreparationError("device_preflight_blocked")
    return selected


def create(request):
    system, _ = require_platform(("Darwin", "arm64"), ("Windows", "x64"))
    direct_mode = (
        request.workspace is None and request.preflight is None
        and request.model_path is not None and request.output_root is not None
    )
    if not direct_mode:
        request = resolve_candidate_inputs(request)
    if (system == "Darwin" and (request.engine_path is None or request.runtime_receipt is not None)) or (
        system == "Windows" and (request.runtime_receipt is None or request.engine_path is not None)
    ):
        raise PreparationError("invalid_input")
    bundle_file = request.bundle_path
    bundle_raw = bundle_wrapper = None
    if not bundle_file.is_absolute() and not bundle_file.exists():
        from inferyard.bundles.registry import resolve_bundle_spec_document

        _, bundle_raw, bundle_wrapper, bundle = resolve_bundle_spec_document(str(bundle_file))
    inputs = (request.preflight, bundle_file if bundle_raw is None else None, request.engine_path, request.runtime_receipt, request.model_source_record)
    out = new_path(request.out, inputs)
    results = request.output_root.resolve()
    if results.is_relative_to(out) or results.is_relative_to(Path(__file__).resolve().parents[1]) or (results.exists() and not results.is_dir()):
        raise PreparationError("invalid_input")
    selected = (
        _direct_model_selection(request.model_path.resolve(strict=True), results, system)
        if direct_mode
        else selected_preflight(request.preflight, system)
    )
    if bundle_wrapper is not None:
        require_review(bundle_wrapper)
    else:
        bundle_wrapper, bundle = load_local_bundle_cached(bundle_file)
    if system == "Darwin":
        if not direct_mode:
            selected = fresh_macos(selected, results)
        engine_path = request.engine_path.resolve(strict=True)
        library_map = libraries(engine_path, ("*.dylib",))
        if len(library_map) == 1 or (selected["mode"] == "metal" and "libggml-metal.dylib" not in library_map):
            raise PreparationError("invalid_library_manifest")
        manifest_path = out / "engine-sha256.json"
        engine_release = resolve_llama_server_release(query_version(engine_path, LLAMA_SERVER_VERSION_PATTERN))
    else:
        profile, engine_path, manifest_path = verify_receipt(request.runtime_receipt, mode=selected["mode"])
        library_map, engine_release = profile["libraries"], RELEASE
        query_version(engine_path, VERSION_PATTERN)
    engine, model = hash_file(engine_path), stat_identity(Path(selected["model_path"]))
    new_path(request.out, (*inputs, model.path))
    metadata, template_raw = model_template(model.path)
    template_path = out / "chat-template.jinja"
    from inferyard.provisioning.model_source import source_declaration

    repo, revision = source_declaration(
        request.model_source_record, model, repo=request.model_repo, revision=request.model_revision
    )
    reasoning_mode = getattr(request, "reasoning_mode", None) or "off"
    if reasoning_mode not in ("off", "on") or (request.benchmark_profile == "context-speed" and reasoning_mode == "on"):
        raise PreparationError("invalid_input")
    if request.benchmark_profile != "context-speed":
        from inferyard.config.local_engines.candidate_batch import MAX_GENERATION_TOKENS, bundle_target_max_tokens

        target_tokens = min(bundle_target_max_tokens(bundle, reasoning_mode), MAX_GENERATION_TOKENS)
        if target_tokens > selected["context_size"]:
            arch = metadata.get("general.architecture")
            raw_ctx = metadata.get(f"{arch}.context_length") if isinstance(arch, str) else None
            model_ctx = raw_ctx if type(raw_ctx) is int and raw_ctx > 0 else None
            raised = max(selected["context_size"], min(target_tokens, model_ctx)) if model_ctx is not None else target_tokens
            selected = {**selected, "context_size": raised}
    max_tokens = resolve_max_tokens(bundle, selected["context_size"], reasoning_mode=reasoning_mode)
    resolved_bundle_path = (out / f"{bundle['bundle_id']}.json") if bundle_raw is not None else bundle_file.resolve()
    shared = dict(repo=repo, revision=revision, port=request.port, max_tokens=max_tokens, reasoning_mode=reasoning_mode)
    if system == "Darwin":
        from inferyard.platforms.identity import environment_snapshot

        config = build_macos_config(
            selected, model, metadata, template_raw.decode(), template_path, manifest_path,
            engine, engine_release, resolved_bundle_path, bundle["version"], results,
            environment_snapshot(), **shared,
        )
    else:
        config = build_windows_config(
            selected, model, metadata, template_raw.decode(), template_path, engine,
            {"release": RELEASE, "runtime_library_manifest": str(manifest_path)},
            resolved_bundle_path, bundle["version"], results, **shared,
        )
    if request.benchmark_profile == "context-speed":
        from inferyard.config.context_speed_plan import experiment_for

        apply_recipe(config, metadata, request.context_size)
        experiment_for(config, bundle_wrapper or bundle)
    else:
        from inferyard.config.local_engines.candidate_batch import default_bundle_timeout_seconds

        config["execution"]["timeout_seconds"] = default_bundle_timeout_seconds(bundle, reasoning_mode)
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
        **({"device_preflight": str(request.preflight.resolve())} if request.preflight is not None else {}),
    }
    return finish(output, "preparation.json", "config_candidate.v1", details)
