"""Freeze local installations, model metadata and declared formal conditions."""

from __future__ import annotations

from copy import deepcopy
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.config.loader import cache_bundle_document, verify_rendered_config

if TYPE_CHECKING:
    from inferyard.application.types import CommandRequest
    from inferyard.contracts.json_digest import JSONRecord

    from .candidate_batch import _BundleTarget

type _AdoptedService = tuple[list[str], str, int, str, Path | None, Path | None, str | None]
type _ModelDefaults = tuple[
    Path, int, str, str, Path | None, Path | None, str | None, JSONRecord | None, Path | None
]
from inferyard.config.toml_writer import render
from inferyard.contracts.engine_profiles import REASONING_MODES, STRATA_SERVER_FAMILIES
from inferyard.contracts.schemas_config import CONFIG_DEFAULTS
from inferyard.contracts.validation import json_bytes, validate_document
from inferyard.errors import PreflightError
from inferyard.platforms.identity import environment_snapshot
from inferyard.platforms.local_engines.startup import (
    _executable_matches, _optional_value, is_omlx_rewritten_argv, validate_arguments,
)
from inferyard.provisioning.preparation_io import (
    NewDirectory, PreparationError, base_details, finish, read_json, require_platform, sha256,
)

from .candidate_batch import (
    DEFAULT_CONTEXT_SIZE, _llama_cpp_bundled_backends, batch_target_max_tokens,
    build_candidate_description, default_batch_context, default_bundle_timeout_seconds,
    default_llama_cpp_backend, extract_bundle_targets, model_kind, read_model_template,
    reasoning_modes, resolve_bundle_max_tokens, resolve_engine_source, validate_port,
)
from .launch import StartupOptions, startup
from .polystrata import (
    UPSTREAM_DEFAULT_CONTEXT, inspect_polystrata_payload, resolve_polystrata_model,
)
from .polystrata_assets import fallback_config_dir_asset, polystrata_bases

_DEVICE_IDS = {"Darwin": "LAB-MACOS-001", "Linux": "LAB-LINUX-001", "Windows": "LAB-WINDOWS-001"}
template = read_model_template
_resolve_bundle_max_tokens = resolve_bundle_max_tokens


@dataclass(frozen=True, slots=True)
class _AdoptTarget:
    pid: int
    system: str
    family: str
    installation: JSONRecord
    runtime: JSONRecord
    expected_model: Path
    context: int
    served: str
    fallback_tokenizer: Path | None


@dataclass(frozen=True, slots=True)
class _BatchContext:
    request: CommandRequest
    installation: JSONRecord
    runtime: JSONRecord
    inferred_mode: str | None
    engine_locator: Path
    family: str
    system: str
    model_input: Path
    results: Path
    port: int
    reusing_managed: bool
    environment: JSONRecord
    resolved_mode: str | None
    budget_mode: str | None
    batch_context: int
    polystrata_min_context: int | None


@dataclass(frozen=True, slots=True)
class _PreparedLaunch:
    model: Path
    args: list[str]
    cwd: str
    context: int
    served: str
    backend: str
    fallback_tokenizer: Path | None
    polystrata_config_path: Path | None
    polystrata_config_sha256: str | None
    derived_polystrata_config: JSONRecord | None
    polystrata_log_path: Path | None
    omlx_base: Path | None


def _observe_managed_process(pid: int, system: str) -> tuple[list[str], Path, Path]:
    from inferyard.platforms import engine_fit_macos as native

    psutil = native.psutil_module()
    try:
        if system == "Darwin":
            _, arguments, _, executable, cwd = native.service_process_state(pid, psutil)
        else:
            from inferyard.platforms.local_engines.service import _psutil_process_state, _verify_same_user

            _verify_same_user(psutil.Process(pid), psutil)
            _, arguments, _, executable, cwd = _psutil_process_state(pid, psutil)
    except (OSError, ValueError, IndexError, PreflightError, psutil.Error) as exc:
        raise PreparationError("local_engine_service_unavailable") from exc
    if not arguments:
        raise PreparationError("local_engine_service_unavailable")
    return list(arguments), executable, cwd


def _adopt_strata_service(args: list[str], cwd: str, target: _AdoptTarget) -> _AdoptedService:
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
    running_asset, existing_ctx, _, running_tok = inspect_polystrata_payload(
        payload, ps_cfg_path, polystrata_bases(target.installation, ps_cfg_path)
    )
    running_asset = running_asset or fallback_config_dir_asset(ps_cfg_path)
    if running_asset is None or running_asset != target.expected_model:
        raise PreparationError("local_engine_model_argument_mismatch")
    raw_served = payload.get("model_name")
    adopted_served = raw_served.strip() if isinstance(raw_served, str) and raw_served.strip() else target.served
    return (
        args,
        cwd,
        existing_ctx if existing_ctx is not None else UPSTREAM_DEFAULT_CONTEXT,
        adopted_served,
        target.fallback_tokenizer if target.fallback_tokenizer is not None else running_tok,
        ps_cfg_path,
        sha256(raw_bytes),
    )


def _adopt_standard_service(args: list[str], cwd: str, target: _AdoptTarget) -> _AdoptedService:
    ctx_flags = {
        "llama-cpp": {"-c", "--ctx-size"},
        "mlx-lm": {"--max-model-len"},
        "vllm": {"--max-model-len"},
        "omlx": set(),
    }[target.family]
    try:
        obs_ctx = _optional_value(args, ctx_flags) if ctx_flags else None
        obs_served = _optional_value(args, {"-a", "--alias", "--served-model-name"})
    except PreflightError as exc:
        raise PreparationError(str(exc)) from exc
    adopted_ctx = target.context
    if obs_ctx is not None:
        try:
            adopted_ctx = int(obs_ctx)
        except ValueError as exc:
            raise PreparationError("invalid_input") from exc
        if adopted_ctx <= 0:
            raise PreparationError("invalid_input")
    adopted_served = obs_served.strip() if obs_served and obs_served.strip() else target.served
    return args, cwd, adopted_ctx, adopted_served, target.fallback_tokenizer, None, None


def _adopt_running_managed_service(target: _AdoptTarget) -> _AdoptedService:
    arguments, executable, observed_cwd = _observe_managed_process(target.pid, target.system)
    if not _executable_matches(target.family, executable, Path(target.installation["executable"])):
        raise PreparationError("local_engine_executable_mismatch")
    if target.family == "omlx" and is_omlx_rewritten_argv(arguments):
        raise PreparationError("local_engine_startup_mismatch")
    args, cwd = list(arguments[1:]), str(observed_cwd)
    runtime_inst = target.runtime["installation"]
    if (
        target.family not in STRATA_SERVER_FAMILIES
        and isinstance(runtime_inst, dict)
        and cwd != runtime_inst["working_directory"]
    ):
        runtime_inst["working_directory"] = target.installation["working_directory"] = cwd
    if target.family in STRATA_SERVER_FAMILIES:
        return _adopt_strata_service(args, cwd, target)
    return _adopt_standard_service(args, cwd, target)


def _infer_llama_cpp_backend(args: list[str], system: str, exe_path: Path | None = None) -> str:
    from inferyard.contracts.engine_profiles import llama_arguments

    ngl_value = llama_arguments(args).get("gpu_layers")
    if ngl_value is not None and ngl_value.strip().lower() in ("0", "none"):
        return "cpu"
    if system != "Darwin" and ngl_value is None:
        return "cpu"
    backend = default_llama_cpp_backend(exe_path, system)
    if backend == "cpu" and system != "Darwin" and ngl_value is not None:
        bundled = _llama_cpp_bundled_backends(exe_path, system)
        if bundled is not None and len(bundled) == 1:
            return next(iter(bundled))
    return backend


def _default_non_strata_backend(ctx: _BatchContext) -> str:
    if ctx.family == "llama-cpp":
        if ctx.reusing_managed and ctx.inferred_mode is None:
            return "cpu"
        return ctx.inferred_mode or default_llama_cpp_backend(
            Path(ctx.installation["executable"]), ctx.system
        )
    return "metal" if ctx.system == "Darwin" else "cpu"


def _resolve_model_defaults(ctx: _BatchContext, out: Path) -> _ModelDefaults:
    req = ctx.request
    if ctx.family in STRATA_SERVER_FAMILIES:
        cand_parent = out.resolve().parent
        log_root = cand_parent.parent if cand_parent.name == "candidates" else cand_parent
        ps_log_path = log_root / "logs" / "polystrata-engine.log"
        model, ps_cfg_path, derived_ps_cfg, context, fallback_tok, served, backend = resolve_polystrata_model(
            ctx.installation, ctx.model_input, out, getattr(req, "context_size"),
            system=ctx.system, served_model=getattr(req, "served_model"), port=ctx.port,
            include_vision=False, managed_log_path=ps_log_path, min_context=ctx.polystrata_min_context,
        )
        cfg_bytes = json_bytes(derived_ps_cfg) if derived_ps_cfg is not None else ps_cfg_path.read_bytes()
        return model, context, served, backend, fallback_tok, ps_cfg_path, sha256(cfg_bytes), derived_ps_cfg, ps_log_path
    model = ctx.model_input
    served = getattr(req, "served_model") or (model.name if ctx.family == "omlx" else "inferyard-local-model")
    return model, ctx.batch_context, served, _default_non_strata_backend(ctx), None, None, None, None, None


def _resolve_target_launch(
    ctx: _BatchContext, out: Path, cached_adopted: _AdoptedService | None
) -> tuple[_PreparedLaunch, _AdoptedService | None]:
    (
        model, context, served, backend, fallback_tok,
        ps_cfg_path, ps_cfg_sha, derived_ps_cfg, ps_log_path,
    ) = _resolve_model_defaults(ctx, out)
    omlx_base: Path | None = None
    if ctx.reusing_managed:
        if cached_adopted is None:
            target = _AdoptTarget(
                pid=getattr(ctx.request, "server_pid"),
                system=ctx.system,
                family=ctx.family,
                installation=ctx.installation,
                runtime=ctx.runtime,
                expected_model=model,
                context=context,
                served=served,
                fallback_tokenizer=fallback_tok,
            )
            cached_adopted = _adopt_running_managed_service(target)
        args, cwd, context, served, fallback_tok, adopted_ps_path, adopted_ps_sha = cached_adopted
        if ctx.family in STRATA_SERVER_FAMILIES:
            ps_cfg_path, ps_cfg_sha, derived_ps_cfg = adopted_ps_path, adopted_ps_sha, None
        elif ctx.family == "llama-cpp":
            backend = _infer_llama_cpp_backend(args, ctx.system, Path(ctx.installation["executable"]))
    else:
        omlx_base = out / "omlx-base" if ctx.family == "omlx" else None
        opts = StartupOptions(polystrata_config=ps_cfg_path, omlx_base_path=omlx_base, backend=backend)
        args, cwd = startup(ctx.installation, model, served, context, ctx.port, options=opts)
    spec = _PreparedLaunch(
        model=model, args=args, cwd=cwd, context=context, served=served, backend=backend,
        fallback_tokenizer=fallback_tok, polystrata_config_path=ps_cfg_path,
        polystrata_config_sha256=ps_cfg_sha, derived_polystrata_config=derived_ps_cfg,
        polystrata_log_path=ps_log_path, omlx_base=omlx_base,
    )
    return spec, cached_adopted


def _build_engine_and_conditions(
    ctx: _BatchContext, out: Path, spec: _PreparedLaunch, runtime_sha: str
) -> tuple[JSONRecord, JSONRecord]:
    engine_section = {
        "adapter": "local_openai_v1",
        "family": ctx.family,
        "backend": spec.backend,
        "installation_path": str(out / "installation.json"),
        "installation_sha256": runtime_sha,
        "startup_args": spec.args,
        "working_directory": spec.cwd,
        "environment": ctx.installation["environment"],
        "served_model": spec.served,
    }
    if spec.polystrata_config_path is not None:
        engine_section["polystrata_config_path"] = str(spec.polystrata_config_path)
        engine_section["polystrata_config_sha256"] = spec.polystrata_config_sha256
    if getattr(ctx.request, "prompt_cache") is not None:
        engine_section["tuning"] = {"prompt_cache": getattr(ctx.request, "prompt_cache")}

    ac_state = ctx.environment.get("ac_online")
    conditions = {
        "context_size": spec.context,
        "cache_policy": "unknown",
        "ac_online": bool(ac_state) if ac_state is not None else True,
        "profile": ctx.environment.get("profile") or "unknown",
        "governor": ctx.environment.get("governor") or "unknown",
        "epp": ctx.environment.get("epp") or "unknown",
        "allow_unknown_environment": True,
        "model_loaded": True,
        "background_load": "operator declaration; verified before execution",
    }
    if ctx.environment.get("macos_power_policy") is not None:
        conditions["macos_power_policy"] = ctx.environment["macos_power_policy"]
    return engine_section, conditions


def _build_candidate_config(
    ctx: _BatchContext,
    bundle_resolved: Path,
    bundle: JSONRecord,
    out: Path,
    spec: _PreparedLaunch,
    template_meta: tuple[str, str],
) -> tuple[JSONRecord, bytes, str]:
    req = ctx.request
    display_name, template_sha = template_meta
    resolved_kind = model_kind(spec.model)
    runtime_bytes = json_bytes(ctx.runtime)
    declaration_sha256 = sha256(json_bytes(ctx.runtime["installation"]))
    engine_section, conditions = _build_engine_and_conditions(ctx, out, spec, sha256(runtime_bytes))
    generation = {
        "temperature": 0,
        "max_tokens": _resolve_bundle_max_tokens(
            bundle, spec.context, explicit_max_tokens=getattr(req, "max_tokens"), resolved_mode=ctx.budget_mode
        ),
    }
    if ctx.resolved_mode is not None:
        generation["reasoning_mode"] = ctx.resolved_mode

    config: JSONRecord = dict(deepcopy(CONFIG_DEFAULTS))
    config.update(
        schema_version=3,
        definition="local-engine-config.v1",
        device={"id": _DEVICE_IDS.get(ctx.system, "LAB-MACOS-001"), "client_position": "same_host_native"},
        bundle={"path": str(bundle_resolved), "version": bundle["version"]},
        model={
            "display_name": display_name,
            "repo": getattr(req, "model_repo") or "local",
            "revision": getattr(req, "model_revision") or "local",
            "kind": resolved_kind,
            "local_path": str(spec.model),
            "packing": {"gguf": "GGUF", "strata": "Strata"}.get(resolved_kind, "directory"),
            "template_path": str(out / "chat-template.jinja"),
            "template_sha256": template_sha,
        },
        engine=engine_section,
        endpoint={"url": f"http://127.0.0.1:{ctx.port}", "server_pid": 1, "process_start_ticks": 1},
        generation=generation,
        conditions=conditions,
        safety={"interval_seconds": 1, "check_environment": False},
    )
    config["output"].update(root=str(ctx.results), min_available_memory_bytes=1024**3)
    config["execution"].update(
        timeout_seconds=getattr(req, "timeout_seconds") or default_bundle_timeout_seconds(bundle, ctx.budget_mode),
        idle_wait_seconds=30,
    )
    config["telemetry"].update(service_rss_required=True)
    validate_document("config", config)
    if ctx.reusing_managed:
        try:
            validate_arguments(config)
        except PreflightError as exc:
            raise PreparationError(str(exc)) from exc
    return config, runtime_bytes, declaration_sha256


def _write_candidate_dir(
    ctx: _BatchContext,
    target_row: _BundleTarget,
    config: JSONRecord,
    spec: _PreparedLaunch,
    artifacts: tuple[bytes, bytes, str],
) -> tuple[JSONRecord, JSONRecord]:
    bundle_resolved, bundle, out, bundle_raw, bundle_wrapper = target_row
    runtime_bytes, template_raw, declaration_sha256 = artifacts
    content = render(config)
    roots = (ctx.engine_locator, ctx.model_input) if bundle_raw is not None else (
        ctx.engine_locator, ctx.model_input, bundle_resolved
    )
    output = NewDirectory(out, roots)
    if bundle_raw is not None:
        cache_bundle_document(output.write(bundle_resolved.name, bundle_raw), str(bundle["version"]), bundle_wrapper)
    output.write("installation.json", runtime_bytes)
    output.write("chat-template.jinja", template_raw)
    if spec.omlx_base is not None:
        output.directory("omlx-base")
    if spec.derived_polystrata_config is not None:
        if spec.polystrata_log_path is not None:
            spec.polystrata_log_path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        output.write("strata-candidate.json", json_bytes(spec.derived_polystrata_config))
    candidate_path = output.write("candidate.toml", content.encode())
    if not verify_rendered_config(candidate_path, content, config):
        raise PreparationError("serialization_mismatch", 4)
    details = {
        **base_details(output.path),
        "candidate": str(candidate_path),
        "installation": str(out / "installation.json"),
        "declaration_sha256": declaration_sha256,
        "family": ctx.family,
        "model": str(spec.model),
        "bundle": str(bundle_resolved),
    }
    if spec.polystrata_config_path:
        details["polystrata_config"] = str(spec.polystrata_config_path)
    saved_details = finish(output, "preparation.json", "local-engine-candidate.v1", details)
    prepared = {
        "bundle": str(bundle_resolved),
        "bundle_id": str(bundle.get("bundle_id") or bundle_resolved.stem),
        "out": str(output.path),
        "candidate": str(candidate_path),
        "description": build_candidate_description(config, ctx.runtime, declaration_sha256),
    }
    return saved_details, prepared


def _build_batch_context(request: CommandRequest) -> tuple[_BatchContext, list[_BundleTarget]]:
    if request.model_path is None or request.output_root is None:
        raise PreparationError("local_engine_explicit_model_and_results_required")
    installation, runtime, inferred_mode, engine_locator = resolve_engine_source(request)
    family = installation["family"]
    raw_mode = getattr(request, "reasoning_mode", None)
    if raw_mode is not None and raw_mode not in REASONING_MODES:
        raise PreparationError("invalid_input")
    allowed = (
        (("Darwin", "arm64"), ("Linux", "x64"), ("Windows", "x64"))
        if family in (*STRATA_SERVER_FAMILIES, "llama-cpp")
        else (("Darwin", "arm64"),)
    )
    system, _ = require_platform(*allowed)
    model_input, results = request.model_path.resolve(strict=True), request.output_root.resolve()
    if results.exists() and not results.is_dir():
        raise PreparationError("invalid_input")
    targets = extract_bundle_targets(request, engine_locator, model_input, results)
    reusing_managed = request.server_pid is not None
    resolved_mode, budget_mode = reasoning_modes(family, raw_mode, model_input)
    batch_context = (
        request.context_size
        if request.context_size is not None
        else (DEFAULT_CONTEXT_SIZE if reusing_managed else default_batch_context(targets, budget_mode, model_input))
    )
    polystrata_min_context = (
        None if request.context_size is not None or reusing_managed else batch_target_max_tokens(targets, budget_mode)
    )
    ctx = _BatchContext(
        request=request, installation=installation, runtime=runtime, inferred_mode=inferred_mode,
        engine_locator=engine_locator, family=family, system=system, model_input=model_input,
        results=results, port=validate_port(request.port), reusing_managed=reusing_managed,
        environment=environment_snapshot(), resolved_mode=resolved_mode, budget_mode=budget_mode,
        batch_context=batch_context, polystrata_min_context=polystrata_min_context,
    )
    return ctx, targets


def create(request: CommandRequest) -> JSONRecord:
    ctx, targets = _build_batch_context(request)
    cached_display_name: str | None = None
    cached_template_raw: bytes | None = None
    cached_template_sha: str | None = None
    cached_adopted: _AdoptedService | None = None
    prepared_candidates: list[JSONRecord] = []
    first_details: JSONRecord | None = None

    for target_row in targets:
        bundle_resolved, bundle, out, _, _ = target_row
        spec, cached_adopted = _resolve_target_launch(ctx, out, cached_adopted)
        if cached_template_raw is None:
            cached_display_name, cached_template_raw = read_model_template(
                spec.model, fallback_tokenizer=spec.fallback_tokenizer
            )
            cached_template_sha = sha256(cached_template_raw)
        assert cached_display_name is not None and cached_template_sha is not None
        config, runtime_bytes, declaration_sha256 = _build_candidate_config(
            ctx, bundle_resolved, bundle, out, spec, (cached_display_name, cached_template_sha)
        )
        saved_details, prepared = _write_candidate_dir(
            ctx, target_row, config, spec, (runtime_bytes, cached_template_raw, declaration_sha256)
        )
        if first_details is None:
            first_details = dict(saved_details)
        prepared_candidates.append(prepared)

    assert first_details is not None
    first_details["candidates"] = prepared_candidates
    return first_details
