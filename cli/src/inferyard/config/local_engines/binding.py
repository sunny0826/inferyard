"""Persist a verified service identity into a new immutable binding output."""

from pathlib import Path

from inferyard.config.loader import LoadedConfig, load_config, verify_rendered_config
from inferyard.config.service_binding import arguments as process_arguments
from inferyard.config.toml_writer import render
from inferyard.contracts.endpoint import validate_endpoint
from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES
from inferyard.contracts.local_engines import parse_absolute_path
from inferyard.contracts.validation import json_bytes
from inferyard.errors import PreflightError
from inferyard.platforms.identity import hash_file, process_start_ticks
from inferyard.platforms.local_engines import bind_service
from inferyard.platforms.local_engines.assets import seed_bound_json_cache
from inferyard.platforms.local_engines.service import validate_binding
from inferyard.platforms.local_engines.startup import _optional_value
from inferyard.platforms.startup_arguments import replace_arguments
from inferyard.provisioning.preparation_io import (
    NewDirectory, PreparationError, base_details, finish, new_path, sha256,
)


def _reconcile_polystrata_sibling_config(config: dict, pid: int, expected_start: int) -> None:
    engine = config["engine"]
    if engine.get("family") not in STRATA_SERVER_FAMILIES:
        return
    try:
        live_argv = process_arguments(pid)
        if process_start_ticks(pid) != expected_start or len(live_argv) < 2:
            return
        live_cfg_raw = _optional_value(live_argv[2:], {"--config"})
    except (OSError, ValueError, PreflightError):
        return
    if not live_cfg_raw or live_cfg_raw == engine.get("polystrata_config_path"):
        return
    if parse_absolute_path(live_cfg_raw) is None:
        return
    live_cfg_path = Path(live_cfg_raw)
    try:
        if live_cfg_path.is_symlink() or not live_cfg_path.is_file():
            return
        hash_file(live_cfg_path, engine["polystrata_config_sha256"])
    except (OSError, PreflightError):
        return
    rewritten = replace_arguments(engine["startup_args"], {"--config": live_cfg_raw})
    if rewritten != list(live_argv[1:]):
        return
    engine["startup_args"] = rewritten
    engine["polystrata_config_path"] = live_cfg_raw


def prepare(request, *, loaded: LoadedConfig | None = None):
    validate_endpoint(request.endpoint_url)
    out = new_path(request.out, (request.candidate,))
    config = (loaded or load_config(request.candidate)).config.to_dict()
    if type(request.server_pid) is not int or request.server_pid <= 0:
        raise PreparationError("invalid_input")
    start = process_start_ticks(request.server_pid)
    config["endpoint"].update(
        url=request.endpoint_url, server_pid=request.server_pid, process_start_ticks=start,
    )
    config["endpoint"].pop("binding_path", None)
    config["endpoint"].pop("binding_sha256", None)
    _reconcile_polystrata_sibling_config(config, request.server_pid, start)
    binding = bind_service(config)
    binding_raw = json_bytes(binding)
    binding_sha = sha256(binding_raw)
    config["endpoint"].update(binding_path=str(out / "binding.json"), binding_sha256=binding_sha)
    content = render(config)
    output = NewDirectory(request.out, (request.candidate,))
    binding_target = output.write("binding.json", binding_raw)
    target = output.write("config.toml", content.encode())
    if not verify_rendered_config(target, content, config):
        raise PreparationError("serialization_mismatch", 4)
    validate_binding(binding, config)
    seed_bound_json_cache(binding_target, binding_sha, binding_raw)
    return finish(
        output, "preparation.json", "local-engine-binding-output.v1",
        {
            **base_details(output.path), "config": str(target), "candidate": str(request.candidate.resolve()),
            "pid": request.server_pid, "start_ticks": start, "endpoint": request.endpoint_url,
            "binding": str(out / "binding.json"),
        },
    )


def describe_legacy(config):
    model, engine = config["model"], config["engine"]
    return {
        "schema_version": 3, "definition": "engine-description.v1", "adapter": engine["adapter"],
        "launch": {
            "kind": "direct_process", "argv": [engine["binary_path"], *engine["startup_args"]],
            "working_directory": None, "environment": None, "ownership": "operator",
        },
        "assets": {
            "engine": {"path": engine["binary_path"], "sha256": engine["binary_sha256"]},
            "model": {"path": model["local_path"], "kind": model.get("kind", "gguf")},
            "template": {"path": model["template_path"], "sha256": model["template_sha256"]},
        },
        "generation": config["generation"], "conditions": config["conditions"],
        "endpoint": config["endpoint"], "model_requests_sent": 0,
    }


def describe(request):
    from inferyard.platforms.local_engines.assets import assets
    from .candidate_batch import build_candidate_description

    config = load_config(request.candidate).config.to_dict()
    if config.get("definition") != "local-engine-config.v1":
        return describe_legacy(config)
    runtime, _, _ = assets(config)
    return build_candidate_description(config, runtime, sha256(json_bytes(runtime["installation"])))
