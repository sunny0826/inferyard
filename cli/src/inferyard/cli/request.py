"""Validate CLI bindings and construct application requests before dispatch."""

import argparse
import math
from collections.abc import Callable
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.contracts.comparison_types import JSONValue
from inferyard.application.types import CommandRequest
from inferyard.cli.arguments import ArgumentError
from inferyard.contracts.endpoint import validate_endpoint
from inferyard.errors import ContractError

if TYPE_CHECKING:
    from inferyard.config.loader import LoadedConfig


def _comparison_experiment_id(values: dict[str, JSONValue]) -> None:
    identifier = values.get("comparison_experiment_id")
    if identifier is not None and (type(identifier) is not str or not identifier.strip()):
        raise ArgumentError("--experiment-id must be nonempty")


def _normalize_bundle_arg(path: Path, preserve_links: bool) -> Path:
    if not path.is_absolute() and path.parent == Path(".") and not path.exists():
        return path
    return path.absolute() if preserve_links else path.resolve()


def _normalize_path_collections(
    options: dict[str, JSONValue], preserve_links: bool
) -> None:
    for key in (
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
    ):
        if options.get(key):
            options[key] = [
                path.absolute() if preserve_links else path.resolve() for path in options[key]
            ]
    if options.get("bundle_paths"):
        options["bundle_paths"] = [
            _normalize_bundle_arg(path, preserve_links) for path in options["bundle_paths"]
        ]


def build_request(
    args: argparse.Namespace, *, config_loader: Callable[[Path], LoadedConfig] | None = None
) -> CommandRequest:
    if config_loader is None:
        from inferyard.config.loader import load_config

        config_loader = load_config
    values = vars(args)
    if args.command == "join":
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
    if args.command == "plan" and bool(values.get("preset")) != bool(values.get("config")):
        raise ArgumentError("--config requires --preset and vice versa")
    if args.command == "compare-plan":
        _comparison_experiment_id(values)
    if args.command == "serve prepare":
        context = values.get("context_size")
        if type(context) is not int or context <= 0:
            raise ArgumentError("--context-size must be positive")
        port = values.get("port")
        if port is not None and (type(port) is not int or not 1 <= port <= 65535):
            raise ArgumentError("invalid port")
    if args.command == "config create":
        bundle_paths = values.get("bundle_paths") or []
        out_paths = values.get("out_paths") or []
        if not bundle_paths or len(bundle_paths) != len(out_paths):
            raise ArgumentError("each --bundle requires a matching --out")
        values["bundle_path"] = bundle_paths[0]
        values["out"] = out_paths[0]
        if values.get("reasoning_effort") is not None and values.get("reasoning_mode") is not None:
            raise ArgumentError("--reasoning-effort and --reasoning-mode cannot be used together")
        if values.get("benchmark_profile") == "context-speed" and values.get("reasoning_mode") == "on":
            raise ArgumentError("context-speed profile requires reasoning off")
        is_speed = values.get("benchmark_profile") == "context-speed"
        is_legacy_ws = values.get("preflight") is not None or values.get("workspace") is not None
        local = values.get("installation") is not None or (
            not is_speed and not is_legacy_ws and values.get("model_path") is not None
        )
        if local:
            if values.get("model_path") is None or values.get("output_root") is None:
                raise ArgumentError("--installation requires --model and --results")
            if any(
                values.get(key) for key in ("benchmark_profile", "preflight", "model_source_record")
            ):
                raise ArgumentError(
                    "local installations do not accept --profile, --preflight or --model-source"
                )
            context = values.get("context_size")
            tokens = values.get("max_tokens")
            timeout = values.get("timeout_seconds")
            if context is not None and not 1 <= context <= 524288:
                raise ArgumentError("--context-size must be in 1..524288")
            if tokens is not None and not 1 <= tokens <= 8192:
                raise ArgumentError("--max-tokens must be in 1..8192")
            if timeout is not None and (not math.isfinite(timeout) or timeout <= 0):
                raise ArgumentError("--timeout-seconds must be positive and finite")
            if values.get("server_pid") is not None and values["server_pid"] <= 0:
                raise ArgumentError("--service-pid must be positive")
        else:
            if len(bundle_paths) != 1:
                raise ArgumentError("multiple --bundle targets require --model and --results")
            if values.get("installation") is not None:
                raise ArgumentError(
                    "local installations do not accept --profile, --preflight or --model-source"
                )
            disallowed = (
                "served_model",
                "max_tokens",
                "timeout_seconds",
                "server_pid",
                "reasoning_effort",
            )
            if not is_speed:
                disallowed = ("model_path", *disallowed)
            if any(values.get(key) is not None for key in disallowed):
                raise ArgumentError("local model options require --installation")
            if bool(values.get("benchmark_profile")) != bool(values.get("context_size")):
                raise ArgumentError("--profile and --context-size must be provided together")
            if values.get("context_size") not in (None, 65536, 131072, 262144):
                raise ArgumentError("unsupported context-speed context size")
            if values.get("workspace") is None:
                has_preflight = values.get("preflight") is not None
                has_direct_model = is_speed and values.get("model_path") is not None
                if (not has_preflight and not has_direct_model) or values.get("output_root") is None:
                    raise ArgumentError(
                        "--preflight and --results are required without --workspace"
                    )
    if any(pid <= 0 for pid in values.get("protect_pids") or ()):
        raise ArgumentError("protected PID must be positive")
    from_run = values.get("from_run")
    community = args.command in (
        "init",
        "runtime prepare",
        "config assets",
        "config create",
        "config bind",
        "config describe",
    )
    if community:
        if values.get("port") is not None and not 1 <= values["port"] <= 65535:
            raise ArgumentError("invalid port")
        for key in ("model_repo", "model_revision"):
            if values.get(key) is not None and not values[key].strip():
                raise ArgumentError("model declaration must be nonempty")
        if args.command == "config bind":
            validate_endpoint(values["endpoint_url"])
            if values["server_pid"] <= 0:
                raise ArgumentError("PID must be positive")
    fit_execution = args.command == "engine-fit run"
    rerun_execution = args.command == "run" and from_run is not None
    experiment_execution = values.get("frozen_plan") is not None or args.command in (
        "resume",
        "prepare-length",
    )
    if (
        values.get("frozen_plan")
        and values.get("output_root") is None
        and not fit_execution
        and args.command != "compare-engines"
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
    if any(
        values.get(key) is not None
        for key in ("endpoint_url", "server_pid", "output_root", "api_key_env")
    ):
        if not community and not rerun_execution and not experiment_execution and not fit_execution:
            raise ArgumentError("endpoint/PID overrides require rerun or experiment execution")
    if rerun_execution:
        if values.get("endpoint_url") is None or values.get("server_pid") is None:
            raise ArgumentError("rerun requires --endpoint-url and --server-pid")
        validate_endpoint(values["endpoint_url"])
        if values["server_pid"] <= 0:
            raise ContractError("endpoint.server_pid", "must be positive")
    if experiment_execution:
        if (values.get("endpoint_url") is None) != (values.get("server_pid") is None):
            raise ArgumentError("service binding requires both endpoint and PID")
        if values.get("endpoint_url") is not None:
            validate_endpoint(values["endpoint_url"])
            if values["server_pid"] <= 0:
                raise ContractError("endpoint.server_pid", "must be positive")
    if bool(values.get("recovery_confirm")) != bool(values.get("recovery_note")):
        raise ArgumentError("recovery confirmation and note must be provided together")
    config = config_loader(values["config"]) if values.get("config") else None
    options = {
        key: values[key]
        for key in CommandRequest.__dataclass_fields__
        if key not in ("command", "config") and key in values
    }
    preserve_links = (
        community
        or args.command == "model acquire"
        or args.command == "engine acquire"
        or args.command == "engine prepare"
        or args.command == "engine prepare-polystrata"
        or args.command == "engine check"
        or args.command == "engine detect"
        or args.command == "engine init-installation"
        or args.command == "assets scan"
        or args.command == "serve prepare"
        or args.command.startswith("engine-fit ")
    )
    if args.command == "config create" and options.get("workspace") is not None:
        ws = options["workspace"]
        bundle = options["bundle_path"]
        if not bundle.is_absolute() and bundle.parent == Path("."):
            candidate_bundle = ws / "bundles" / (bundle.name + ".json")
            if not bundle.suffix or candidate_bundle.is_file():
                options["bundle_path"] = candidate_bundle
        if options.get("bundle_paths"):
            resolved_list = []
            for item in options["bundle_paths"]:
                if not item.is_absolute() and item.parent == Path("."):
                    cand = ws / "bundles" / (item.name + ".json")
                    if not item.suffix or cand.is_file():
                        item = cand
                resolved_list.append(item)
            options["bundle_paths"] = resolved_list
    for key, value in options.items():
        if isinstance(value, Path):
            if key == "bundle_path" and args.command == "config create":
                options[key] = _normalize_bundle_arg(value, preserve_links)
            else:
                options[key] = value.absolute() if preserve_links else value.resolve()
    _normalize_path_collections(options, preserve_links)
    return CommandRequest(args.command, config=config, **options)
