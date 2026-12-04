"""Bind an existing service's observed identity; no service request or lifecycle operation."""

import os
import platform
from pathlib import Path
from urllib.parse import urlsplit

from inferyard.config.loader import LoadedConfig, load_config, verify_rendered_config
from inferyard.config.toml_writer import render
from inferyard.contracts.endpoint import validate_endpoint
from inferyard.errors import PreflightError
from inferyard.platforms.startup_arguments import replace_arguments
from inferyard.provisioning.preparation_io import (
    NewDirectory,
    PreparationError,
    base_details,
    finish,
    new_path,
    require_platform,
)
from inferyard.platforms.identity import process_start_ticks, sanitized_arguments


def arguments(pid):
    if os.name == "nt":
        from inferyard.platforms.windows_identity import process_arguments

        return process_arguments(pid)
    if platform.system() == "Darwin":
        from inferyard.platforms.macos_identity import process_arguments

        return process_arguments(pid)
    return (Path("/proc") / str(pid) / "cmdline").read_bytes().decode().rstrip("\0").split("\0")


def bind(candidate, pid, endpoint, *, ticks=None, argv=None, loaded: LoadedConfig | None = None):
    validate_endpoint(endpoint)
    if type(pid) is not int or pid <= 0:
        raise PreparationError("invalid_input")
    config = (loaded or load_config(candidate)).config.to_dict()
    read_ticks, read_argv = ticks or process_start_ticks, argv or arguments
    try:
        start = read_ticks(pid)
        command = read_argv(pid)
        current_start = read_ticks(pid)
    except PreflightError as exc:
        if str(exc) in ("service_process_unavailable", "service_identity_unreadable"):
            raise PreparationError(str(exc)) from None
        raise
    if current_start != start:
        raise PreparationError("service_identity_changed")
    origin = urlsplit(endpoint)
    expected = replace_arguments(
        config["engine"]["startup_args"],
        {
            "--host": origin.hostname,
            "--port": str(origin.port or (443 if origin.scheme == "https" else 80)),
        },
    )
    if sanitized_arguments(command[1:]) != expected:
        raise PreparationError("startup_arguments_mismatch")
    config["engine"]["startup_args"] = expected
    config["endpoint"].update(url=endpoint, server_pid=pid, process_start_ticks=start)
    return config, start


def prepare(request):
    loaded_candidate = load_config(request.candidate)
    candidate_config = loaded_candidate.config.to_dict()
    if candidate_config.get("definition") == "local-engine-config.v1":
        from inferyard.config.local_engines.binding import prepare as local_prepare

        return local_prepare(request, loaded=loaded_candidate)
    require_platform(("Linux", "x64"), ("Windows", "x64"), ("Darwin", "arm64"))
    new_path(request.out, (request.candidate,))
    config, start = bind(
        request.candidate, request.server_pid, request.endpoint_url, loaded=loaded_candidate
    )
    try:
        content = render(
            config, comment="Bound to an external service; run performs current probes."
        )
    except ValueError:
        raise PreparationError("serialization_mismatch", 4) from None
    output = NewDirectory(request.out, (request.candidate,))
    out = output.write("config.toml", content.encode())
    if not verify_rendered_config(out, content, config):
        raise PreparationError("serialization_mismatch", 4)
    details = {
        **base_details(output.path),
        "config": str(out),
        "candidate": str(request.candidate.resolve()),
        "pid": request.server_pid,
        "start_ticks": start,
        "endpoint": request.endpoint_url,
        "preparation": str(output.path / "preparation.json"),
    }
    return finish(output, "preparation.json", "config_binding.v1", details)
