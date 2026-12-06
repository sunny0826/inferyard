"""Validate CLI bindings and construct application requests before dispatch."""

import argparse
import math
from collections.abc import Callable
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.application.types import CommandRequest
from inferyard.cli.arguments import ArgumentError
from inferyard.contracts.comparison_types import JSONValue
from inferyard.contracts.endpoint import validate_endpoint
from inferyard.errors import ContractError

if TYPE_CHECKING:
    from inferyard.config.loader import LoadedConfig

_COMMUNITY_COMMANDS = frozenset(
    {"init", "runtime prepare", "config assets", "config create", "config bind", "config describe"}
)
_PRESERVE_LINK_COMMANDS = _COMMUNITY_COMMANDS | frozenset(
    {
        "model acquire",
        "model acquire-polystrata",
        "engine acquire",
        "engine prepare",
        "engine prepare-polystrata",
        "engine prepare-strata",
        "engine prepare-venv",
        "engine check",
        "engine detect",
        "engine init-installation",
        "assets scan",
        "serve prepare",
    }
)
_PATH_LIST_KEYS = (
    "report_runs",
    "models_roots",
    "engine_roots",
    "extra_paths",
    "runtime_roots",
    "left_runs",
    "right_runs",
    "left_configs",
    "right_configs",
    "out_paths",
)


def _normalize_bundle_arg(path: Path, preserve_links: bool) -> Path:
    if not path.is_absolute() and path.parent == Path(".") and not path.exists():
        return path
    return path.absolute() if preserve_links else path.resolve()


def _resolve_ws_bundle(ws: Path, item: Path) -> Path:
    if not item.is_absolute() and item.parent == Path("."):
        candidate = ws / "bundles" / (item.name + ".json")
        if not item.suffix or candidate.is_file():
            return candidate
    return item


def _validate_join(values: dict[str, JSONValue]) -> None:
    from inferyard.contracts.node_protocol import normalize_pair_code

    positional_code = values.pop("pair_code", None)
    flag_code = values.get("code")
    if positional_code and flag_code:
        try:
            if normalize_pair_code(positional_code) != normalize_pair_code(flag_code):
                raise ArgumentError("conflicting pairing codes")
        except ValueError as exc:
            raise ArgumentError(str(exc)) from exc
    raw_code = flag_code or positional_code
    if not raw_code:
        raise ArgumentError("pairing code is required")
    try:
        values["code"] = normalize_pair_code(raw_code)
    except ValueError as exc:
        raise ArgumentError(str(exc)) from exc
    discover_port = values.get("discover_port")
    if discover_port is not None and not 1 <= discover_port <= 65535:
        raise ArgumentError("invalid discovery port")


def _validate_config_create(values: dict[str, JSONValue]) -> None:
    bundle_paths = values.get("bundle_paths") or []
    out_paths = values.get("out_paths") or []
    if not bundle_paths or len(bundle_paths) != len(out_paths):
        raise ArgumentError("each --bundle requires a matching --out")
    values["bundle_path"] = bundle_paths[0]
    values["out"] = out_paths[0]
    is_speed = values.get("benchmark_profile") == "context-speed"
    if is_speed and values.get("reasoning_mode") == "on":
        raise ArgumentError("context-speed profile requires reasoning off")
    is_legacy_ws = values.get("preflight") is not None or values.get("workspace") is not None
    local = values.get("installation") is not None or (
        not is_speed and not is_legacy_ws and values.get("model_path") is not None
    )
    if local:
        if values.get("model_path") is None or values.get("output_root") is None:
            raise ArgumentError("--installation requires --model and --results")
        if any(values.get(k) for k in ("benchmark_profile", "preflight", "model_source_record")):
            raise ArgumentError(
                "local installations do not accept --profile, --preflight or --model-source"
            )
        context, tokens, timeout = (
            values.get("context_size"),
            values.get("max_tokens"),
            values.get("timeout_seconds"),
        )
        if context is not None and not 1 <= context <= 524288:
            raise ArgumentError("--context-size must be in 1..524288")
        if tokens is not None and not 1 <= tokens <= 32768:
            raise ArgumentError("--max-tokens must be in 1..32768")
        if timeout is not None and (not math.isfinite(timeout) or timeout <= 0):
            raise ArgumentError("--timeout-seconds must be positive and finite")
        if values.get("server_pid") is not None and values["server_pid"] <= 0:
            raise ArgumentError("--service-pid must be positive")
        return
    if len(bundle_paths) != 1:
        raise ArgumentError("multiple --bundle targets require --model and --results")
    disallowed = ("served_model", "max_tokens", "timeout_seconds", "server_pid")
    if not is_speed:
        disallowed = ("model_path", *disallowed)
    if any(values.get(k) is not None for k in disallowed):
        raise ArgumentError("local model options require --installation")
    if bool(values.get("benchmark_profile")) != bool(values.get("context_size")):
        raise ArgumentError("--profile and --context-size must be provided together")
    if values.get("context_size") not in (None, 65536, 131072, 262144):
        raise ArgumentError("unsupported context-speed context size")
    if values.get("workspace") is None:
        has_source = values.get("preflight") is not None or (
            is_speed and values.get("model_path") is not None
        )
        if not has_source or values.get("output_root") is None:
            raise ArgumentError("--preflight and --results are required without --workspace")


def _validate_endpoint_pid(values: dict[str, JSONValue]) -> None:
    validate_endpoint(values["endpoint_url"])
    if values["server_pid"] <= 0:
        raise ContractError("endpoint.server_pid", "must be positive")


def build_request(
    args: argparse.Namespace, *, config_loader: Callable[[Path], LoadedConfig] | None = None
) -> CommandRequest:
    if config_loader is None:
        from inferyard.config.loader import load_config

        config_loader = load_config
    values = vars(args)
    cmd = args.command
    if cmd == "join":
        _validate_join(values)
    if cmd == "plan" and bool(values.get("preset")) != bool(values.get("config")):
        raise ArgumentError("--config requires --preset and vice versa")
    if cmd == "compare-plan":
        identifier = values.get("comparison_experiment_id")
        if identifier is not None and (type(identifier) is not str or not identifier.strip()):
            raise ArgumentError("--experiment-id must be nonempty")
    if cmd == "serve prepare":
        context, port = values.get("context_size"), values.get("port")
        if type(context) is not int or context <= 0:
            raise ArgumentError("--context-size must be positive")
        if port is not None and (type(port) is not int or not 1 <= port <= 65535):
            raise ArgumentError("invalid port")
    if cmd == "config create":
        _validate_config_create(values)
    if any(pid <= 0 for pid in values.get("protect_pids") or ()):
        raise ArgumentError("protected PID must be positive")

    community = cmd in _COMMUNITY_COMMANDS
    if community:
        if values.get("port") is not None and not 1 <= values["port"] <= 65535:
            raise ArgumentError("invalid port")
        for key in ("model_repo", "model_revision"):
            if values.get(key) is not None and not values[key].strip():
                raise ArgumentError("model declaration must be nonempty")
        if cmd == "config bind":
            validate_endpoint(values["endpoint_url"])
            if values["server_pid"] <= 0:
                raise ArgumentError("PID must be positive")

    fit_execution = cmd == "engine-fit run"
    rerun_execution = cmd == "run" and values.get("from_run") is not None
    experiment_execution = values.get("frozen_plan") is not None or cmd in (
        "resume",
        "prepare-length",
    )
    if (
        values.get("frozen_plan")
        and values.get("output_root") is None
        and not fit_execution
        and cmd != "compare-engines"
    ):
        raise ArgumentError("--plan requires --output-root")
    if (values.get("workload_id") or values.get("handoff_note")) and not experiment_execution:
        raise ArgumentError("workload and handoff options require experiment execution")
    if values.get("service_binding_path") is not None and (
        not (experiment_execution or rerun_execution)
        or values.get("endpoint_url") is None
        or values.get("server_pid") is None
    ):
        raise ArgumentError("--service-binding requires an explicit rerun or experiment binding")
    if (
        any(values.get(k) is not None for k in ("endpoint_url", "server_pid", "output_root", "api_key_env"))
        and not (community or rerun_execution or experiment_execution or fit_execution)
    ):
        raise ArgumentError("endpoint/PID overrides require rerun or experiment execution")
    if rerun_execution:
        if values.get("endpoint_url") is None or values.get("server_pid") is None:
            raise ArgumentError("rerun requires --endpoint-url and --server-pid")
        _validate_endpoint_pid(values)
    if experiment_execution:
        if (values.get("endpoint_url") is None) != (values.get("server_pid") is None):
            raise ArgumentError("service binding requires both endpoint and PID")
        if values.get("endpoint_url") is not None:
            _validate_endpoint_pid(values)
    if bool(values.get("recovery_confirm")) != bool(values.get("recovery_note")):
        raise ArgumentError("recovery confirmation and note must be provided together")

    config = config_loader(values["config"]) if values.get("config") else None
    options = {
        k: values[k]
        for k in CommandRequest.__dataclass_fields__
        if k not in ("command", "config") and k in values
    }
    preserve_links = cmd in _PRESERVE_LINK_COMMANDS or cmd.startswith("engine-fit ")
    if cmd == "config create" and options.get("workspace") is not None:
        ws = options["workspace"]
        options["bundle_path"] = _resolve_ws_bundle(ws, options["bundle_path"])
        if options.get("bundle_paths"):
            options["bundle_paths"] = [_resolve_ws_bundle(ws, p) for p in options["bundle_paths"]]
    for key, value in options.items():
        if isinstance(value, Path):
            options[key] = (
                _normalize_bundle_arg(value, preserve_links)
                if key == "bundle_path" and cmd == "config create"
                else (value.absolute() if preserve_links else value.resolve())
            )
    for key in _PATH_LIST_KEYS:
        if options.get(key):
            options[key] = [p.absolute() if preserve_links else p.resolve() for p in options[key]]
    if options.get("bundle_paths"):
        options["bundle_paths"] = [
            _normalize_bundle_arg(p, preserve_links) for p in options["bundle_paths"]
        ]
    return CommandRequest(cmd, config=config, **options)
