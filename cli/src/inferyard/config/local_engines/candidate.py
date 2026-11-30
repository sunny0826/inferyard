"""Freeze local installations, model metadata and declared formal conditions."""

from copy import deepcopy
from pathlib import Path

from inferyard.bundles.registry import effective_execution_hints
from inferyard.config.loader import load_config
from inferyard.config.toml_writer import render
from inferyard.contracts.engine_profiles import REASONING_EFFORT_LEVELS, REASONING_MODES
from inferyard.contracts.schemas_config import CONFIG_DEFAULTS
from inferyard.contracts.validation import json_bytes, validate_document
from inferyard.errors import PreflightError
from inferyard.platforms.identity import environment_snapshot
from inferyard.platforms.local_engines.startup import (
    _executable_matches,
    _optional_value,
    validate_arguments,
)
from inferyard.provisioning.preparation_io import (
    NewDirectory,
    PreparationError,
    base_details,
    finish,
    read_json,
    require_platform,
    sha256,
)

from .candidate_batch import (
    build_candidate_description,
    default_llama_cpp_backend,
    extract_bundle_targets,
    read_model_template,
    resolve_engine_source,
)
from .launch import startup
from .polystrata import (
    UPSTREAM_DEFAULT_CONTEXT,
    inspect_polystrata_payload,
    resolve_polystrata_model,
)

_DEVICE_IDS = {
    "Darwin": "LAB-MACOS-001",
    "Linux": "LAB-LINUX-001",
    "Windows": "LAB-WINDOWS-001",
}

template = read_model_template


def _observe_managed_process(pid: int, system: str) -> tuple[list[str], Path, Path]:
    from inferyard.platforms import engine_fit_macos as native

    psutil = native.psutil_module()
    try:
        if system == "Darwin":
            _, arguments, _, executable, cwd = native.service_process_state(pid, psutil)
        else:
            from inferyard.platforms.local_engines.service import (
                _psutil_process_state,
                _verify_same_user,
            )

            proc = psutil.Process(pid)
            _verify_same_user(proc, psutil)
            _, arguments, _, executable, cwd = _psutil_process_state(pid, psutil)
    except (OSError, ValueError, IndexError, PreflightError, psutil.Error) as exc:
        raise PreparationError("local_engine_service_unavailable") from exc
    if not arguments:
        raise PreparationError("local_engine_service_unavailable")
    return list(arguments), executable, cwd


def _adopt_running_managed_service(
    pid: int,
    system: str,
    family: str,
    installation: dict,
    runtime: dict,
    expected_model: Path,
    context: int,
    served: str,
    fallback_tokenizer: Path | None,
):
    arguments, executable, observed_cwd = _observe_managed_process(pid, system)
    if not _executable_matches(family, executable, Path(installation["executable"])):
        raise PreparationError("local_engine_executable_mismatch")
    args = list(arguments[1:])
    cwd = str(observed_cwd)
    if cwd != runtime["installation"]["working_directory"]:
        runtime["installation"]["working_directory"] = cwd
        installation["working_directory"] = cwd
    if family == "polystrata":
        try:
            raw_cfg = _optional_value(args[1:], {"--config"})
        except PreflightError as exc:
            raise PreparationError(str(exc)) from exc
        if not raw_cfg:
            raise PreparationError("polystrata_config_required")
        try:
            ps_cfg_path = Path(raw_cfg).resolve(strict=True)
            raw_bytes = ps_cfg_path.read_bytes()
        except OSError as exc:
            raise PreparationError("polystrata_config_invalid") from exc
        payload = read_json(ps_cfg_path, "polystrata_config_invalid")
        if not isinstance(payload, dict):
            raise PreparationError("polystrata_config_invalid")
        bases: list[Path] = [Path(installation["working_directory"]), ps_cfg_path.parent]
        if installation.get("data_dir"):
            bases.append(Path(installation["data_dir"]))
        running_asset, existing_ctx, _, running_tok = inspect_polystrata_payload(
            payload, ps_cfg_path, tuple(bases)
        )
        if running_asset is None and (
            (ps_cfg_path.parent / "tokenizer_config.json").is_file()
            or (ps_cfg_path.parent / "chat_template.jinja").is_file()
        ):
            running_asset = ps_cfg_path.parent.resolve(strict=True)
        if running_asset is None or running_asset != expected_model:
            raise PreparationError("local_engine_model_argument_mismatch")
        adopted_ctx = existing_ctx if existing_ctx is not None else UPSTREAM_DEFAULT_CONTEXT
        raw_served = payload.get("model_name")
        adopted_served = (
            raw_served.strip()
            if isinstance(raw_served, str) and raw_served.strip()
            else served
        )
        tok = fallback_tokenizer if fallback_tokenizer is not None else running_tok
        return args, cwd, adopted_ctx, adopted_served, tok, ps_cfg_path, sha256(raw_bytes)

    ctx_flags = {
        "llama-cpp": {"-c", "--ctx-size"},
        "mlx-lm": {"--max-model-len"},
        "vllm": {"--max-model-len"},
    }[family]
    try:
        obs_ctx = _optional_value(args, ctx_flags)
        obs_served = _optional_value(args, {"-a", "--alias", "--served-model-name"})
    except PreflightError as exc:
        raise PreparationError(str(exc)) from exc
    adopted_ctx = context
    if obs_ctx is not None:
        try:
            parsed_ctx = int(obs_ctx)
        except ValueError as exc:
            raise PreparationError("invalid_input") from exc
        if parsed_ctx <= 0:
            raise PreparationError("invalid_input")
        adopted_ctx = parsed_ctx
    adopted_served = (
        obs_served.strip() if obs_served is not None and obs_served.strip() else served
    )
    return args, cwd, adopted_ctx, adopted_served, fallback_tokenizer, None, None


def _model_kind(model: Path) -> str:
    try:
        if model.is_dir():
            return "directory"
        if model.is_file() and model.suffix.lower() == ".gguf":
            return "gguf"
    except OSError as exc:
        raise PreparationError("local_engine_model_unreadable") from exc
    raise PreparationError("local_engine_model_unreadable")


def _infer_llama_cpp_backend(args: list[str], system: str) -> str:
    if system == "Darwin":
        return "metal"
    from inferyard.contracts.engine_tuning import llama_arguments

    ngl_value = llama_arguments(args).get("gpu_layers")
    if ngl_value is None or ngl_value.strip().lower() in ("0", "none"):
        return "cpu"
    return default_llama_cpp_backend(None, system)


def _resolve_bundle_max_tokens(
    bundle: dict,
    context: int,
    *,
    explicit_max_tokens: int | None,
    resolved_effort: str | None,
    resolved_mode: str | None,
) -> int:
    if explicit_max_tokens is not None:
        return explicit_max_tokens
    hints = effective_execution_hints(bundle)
    has_svg = any(case.get("category") == "svg" for case in bundle.get("cases", ()))
    if resolved_effort not in (None, "none"):
        reasoning_hints = hints.get("reasoning_max_tokens") or {}
        if resolved_effort in reasoning_hints:
            target_tokens = reasoning_hints[resolved_effort]
        else:
            target_tokens = (
                (4096 if resolved_effort == "low" else 8192)
                if has_svg
                else (2048 if resolved_effort == "low" else 4096)
            )
        return min(target_tokens, context, 8192)
    if resolved_mode == "on":
        reasoning_hints = hints.get("reasoning_max_tokens") or {}
        target_tokens = reasoning_hints.get("medium") or (8192 if has_svg else 4096)
        headroom = min(256, context // 2)
        return min(target_tokens, max(1, context - headroom), 8192)
    default_tokens = hints.get("default_max_tokens") or (4096 if has_svg else 512)
    return min(default_tokens, context, 8192)


def create(request):
    if request.model_path is None or request.output_root is None:
        raise PreparationError("local_engine_explicit_model_and_results_required")
    installation, runtime, inferred_mode, engine_locator = resolve_engine_source(request)
    family = installation["family"]
    raw_effort = getattr(request, "reasoning_effort", None)
    if raw_effort is not None:
        if raw_effort not in REASONING_EFFORT_LEVELS:
            raise PreparationError("invalid_input")
        if family != "polystrata":
            raise PreparationError("reasoning_effort_unsupported")
    raw_mode = getattr(request, "reasoning_mode", None)
    if raw_mode is not None:
        if raw_mode not in REASONING_MODES:
            raise PreparationError("invalid_input")
        if family == "polystrata":
            raise PreparationError("reasoning_mode_unsupported")
    if family in ("polystrata", "llama-cpp"):
        system, _ = require_platform(("Darwin", "arm64"), ("Linux", "x64"), ("Windows", "x64"))
    else:
        system, _ = require_platform(("Darwin", "arm64"))

    model_input = request.model_path.resolve(strict=True)
    results = request.output_root.resolve()
    if results.exists() and not results.is_dir():
        raise PreparationError("invalid_input")
    targets = extract_bundle_targets(request, engine_locator, model_input, results)

    port = 48857 if request.port is None else request.port
    if type(port) is not int or not 1 <= port <= 65535:
        raise PreparationError("invalid_input")

    reusing_managed = family != "lmstudio" and request.server_pid is not None
    environment = environment_snapshot()
    ac_state = environment.get("ac_online")
    resolved_effort = (raw_effort or "none") if family == "polystrata" else None
    resolved_mode = raw_mode if family != "polystrata" else None

    cached_display_name: str | None = None
    cached_template_raw: bytes | None = None
    cached_template_sha: str | None = None
    cached_adopted: tuple | None = None

    prepared_candidates: list[dict] = []
    first_details: dict | None = None

    for bundle_resolved, bundle, out, bundle_raw in targets:
        polystrata_config_path = None
        polystrata_config_sha256 = None
        derived_polystrata_config = None
        polystrata_log_path: Path | None = None
        fallback_tokenizer = None
        if family == "polystrata":
            cand_parent = out.resolve().parent
            log_dir = (
                cand_parent.parent / "logs"
                if cand_parent.name == "candidates"
                else cand_parent / "logs"
            )
            polystrata_log_path = log_dir / "polystrata-engine.log"
            (
                model,
                polystrata_config_path,
                derived_polystrata_config,
                context,
                fallback_tokenizer,
                served,
                backend,
            ) = resolve_polystrata_model(
                installation,
                model_input,
                out,
                request.context_size,
                system=system,
                served_model=request.served_model,
                port=port,
                include_vision=False,
                managed_log_path=polystrata_log_path,
            )
            if derived_polystrata_config is not None:
                polystrata_config_sha256 = sha256(json_bytes(derived_polystrata_config))
            else:
                polystrata_config_sha256 = sha256(polystrata_config_path.read_bytes())
        else:
            model = model_input
            context = request.context_size or 8192
            if family == "llama-cpp":
                backend = inferred_mode or default_llama_cpp_backend(
                    Path(installation["executable"]), system
                )
            else:
                backend = "metal" if system == "Darwin" else "cpu"
            served = request.served_model or "inferyard-local-model"

        if reusing_managed:
            if cached_adopted is None:
                cached_adopted = _adopt_running_managed_service(
                    request.server_pid,
                    system,
                    family,
                    installation,
                    runtime,
                    model,
                    context,
                    served,
                    fallback_tokenizer,
                )
            (
                args,
                cwd,
                context,
                served,
                fallback_tokenizer,
                adopted_ps_path,
                adopted_ps_sha,
            ) = cached_adopted
            if family == "polystrata":
                polystrata_config_path = adopted_ps_path
                polystrata_config_sha256 = adopted_ps_sha
                derived_polystrata_config = None
            elif family == "llama-cpp" and system != "Darwin":
                backend = _infer_llama_cpp_backend(args, system)

        model_kind = _model_kind(model)
        if cached_template_raw is None:
            cached_display_name, cached_template_raw = read_model_template(
                model, fallback_tokenizer=fallback_tokenizer
            )
            cached_template_sha = sha256(cached_template_raw)
        display_name = cached_display_name
        raw_template = cached_template_raw
        template_sha = cached_template_sha

        if not reusing_managed:
            args, cwd = startup(
                installation,
                model,
                served,
                context,
                port,
                request.server_pid,
                polystrata_config=polystrata_config_path,
                backend=backend,
            )

        runtime_bytes = json_bytes(runtime)
        declaration_sha256 = sha256(json_bytes(runtime["installation"]))
        engine_section = {
            "adapter": "local_openai_v1",
            "family": family,
            "backend": backend,
            "installation_path": str(out / "installation.json"),
            "installation_sha256": sha256(runtime_bytes),
            "startup_args": args,
            "working_directory": cwd,
            "environment": installation["environment"],
            "served_model": served,
        }
        if polystrata_config_path is not None:
            engine_section["polystrata_config_path"] = str(polystrata_config_path)
            engine_section["polystrata_config_sha256"] = polystrata_config_sha256

        max_tokens = _resolve_bundle_max_tokens(
            bundle,
            context,
            explicit_max_tokens=request.max_tokens,
            resolved_effort=resolved_effort,
            resolved_mode=resolved_mode,
        )
        generation_section = {
            "temperature": 0,
            "max_tokens": max_tokens,
        }
        if resolved_effort is not None:
            generation_section["reasoning_effort"] = resolved_effort
        if resolved_mode is not None:
            generation_section["reasoning_mode"] = resolved_mode

        config = deepcopy(CONFIG_DEFAULTS)
        config.update(
            schema_version=3,
            definition="local-engine-config.v1",
            device={
                "id": _DEVICE_IDS.get(system, "LAB-MACOS-001"),
                "client_position": "same_host_native",
            },
            bundle={"path": str(bundle_resolved), "version": bundle["version"]},
            model={
                "display_name": display_name,
                "repo": request.model_repo or "local",
                "revision": request.model_revision or "local",
                "kind": model_kind,
                "local_path": str(model),
                "packing": "GGUF" if model_kind == "gguf" else "directory",
                "template_path": str(out / "chat-template.jinja"),
                "template_sha256": template_sha,
            },
            engine=engine_section,
            endpoint={
                "url": f"http://127.0.0.1:{port}",
                "server_pid": 1,
                "process_start_ticks": 1,
            },
            generation=generation_section,
            conditions={
                "context_size": context,
                "cache_policy": "unknown",
                "ac_online": bool(ac_state) if ac_state is not None else True,
                "profile": environment.get("profile") or "unknown",
                "governor": environment.get("governor") or "unknown",
                "epp": environment.get("epp") or "unknown",
                "allow_unknown_environment": True,
                "model_loaded": True,
                "background_load": "operator declaration; verified before execution",
            },
            safety={
                "interval_seconds": 1,
                "check_environment": False,
            },
        )
        if environment.get("macos_power_policy") is not None:
            config["conditions"]["macos_power_policy"] = environment["macos_power_policy"]
        if request.prompt_cache is not None:
            config["engine"]["tuning"] = {"prompt_cache": request.prompt_cache}
        config["output"].update(root=str(results), min_available_memory_bytes=1024**3)
        config["execution"]["timeout_seconds"] = request.timeout_seconds or 600
        config["execution"]["idle_wait_seconds"] = 30
        config["telemetry"]["service_rss_required"] = True
        validate_document("config", config)
        if reusing_managed:
            try:
                validate_arguments(config)
            except PreflightError as exc:
                raise PreparationError(str(exc)) from exc
        content = render(config)
        dir_inputs = (
            (engine_locator, model_input)
            if bundle_raw is not None
            else (engine_locator, model_input, bundle_resolved)
        )
        output = NewDirectory(out, dir_inputs)
        if bundle_raw is not None:
            output.write(bundle_resolved.name, bundle_raw)
        output.write("installation.json", runtime_bytes)
        output.write("chat-template.jinja", raw_template)
        if derived_polystrata_config is not None:
            if polystrata_log_path is not None:
                polystrata_log_path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
            output.write("strata-candidate.json", json_bytes(derived_polystrata_config))
        candidate = output.write("candidate.toml", content.encode())
        if load_config(candidate).config.to_dict() != config:
            raise PreparationError("serialization_mismatch", 4)

        item_details = {
            **base_details(output.path),
            "candidate": str(candidate),
            "installation": str(out / "installation.json"),
            "declaration_sha256": declaration_sha256,
            "family": family,
            "model": str(model),
            "bundle": str(bundle_resolved),
        }
        if polystrata_config_path is not None:
            item_details["polystrata_config"] = str(polystrata_config_path)
        saved_details = finish(
            output,
            "preparation.json",
            "local-engine-candidate.v1",
            item_details,
        )
        if first_details is None:
            first_details = dict(saved_details)
        prepared_candidates.append(
            {
                "bundle": str(bundle_resolved),
                "bundle_id": str(bundle.get("bundle_id") or bundle_resolved.stem),
                "out": str(output.path),
                "candidate": str(candidate),
                "description": build_candidate_description(
                    config, runtime, declaration_sha256
                ),
            }
        )

    assert first_details is not None
    first_details["candidates"] = prepared_candidates
    return first_details
