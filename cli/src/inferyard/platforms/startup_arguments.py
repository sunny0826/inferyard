"""Read, replace, and verify explicitly selected startup options and process bindings."""

from pathlib import Path

from inferyard.errors import PreflightError

_SENSITIVE_OPTIONS = (
    "--api-key",
    "--api-key-file",
    "--password",
    "--token",
    "-hft",
    "--hf-token",
)


def argument_values(arguments, options):
    """Yield each selected option's position, name and value; missing values are None."""
    for index, argument in enumerate(arguments):
        option, separator, inline = argument.partition("=")
        if option in options:
            value = (
                inline
                if separator
                else (arguments[index + 1] if index + 1 < len(arguments) else None)
            )
            yield index, option, value


def model_argument(arguments):
    """Return a single unambiguous model value, or None for missing/invalid bindings."""
    values = [value for _, _, value in argument_values(arguments, ("-m", "--model"))]
    if len(values) != 1 or not values[0] or values[0].startswith("-"):
        return None
    return values[0]


def replace_arguments(arguments, replacements, *, expected_values=None):
    """Keep argv spelling/order and replace only existing selected option values."""
    result = list(arguments)
    for index, option, value in argument_values(arguments, replacements):
        if value is None:
            continue
        if expected_values and option in expected_values and value != expected_values[option]:
            continue
        if "=" in arguments[index]:
            result[index] = option + "=" + replacements[option]
        else:
            result[index + 1] = replacements[option]
    return result


def sanitized_arguments(arguments: list[str]) -> list[str]:
    result = []
    skip = False
    for argument in arguments:
        if skip:
            skip = False
            continue
        option = argument.split("=", 1)[0]
        if option in _SENSITIVE_OPTIONS:
            skip = "=" not in argument
            continue
        result.append(argument)
    return result


def verify_model_argument(args: list[str], cwd: Path, model) -> None:
    model_path = model_argument(args)
    if model_path is None:
        raise PreflightError("service_model_mapping_unverified")
    candidate = Path(model_path)
    if not candidate.is_absolute():
        candidate = cwd / candidate
    observed = candidate.stat()
    if (observed.st_dev, observed.st_ino) != (model.device, model.inode):
        raise PreflightError("service_model_argument_mismatch")


def verify_process_pipeline(
    config: dict,
    model,
    engine,
    *,
    get_start_ticks,
    open_process,
    match_exe,
    read_args,
    has_slots_debug,
    read_cwd,
    check_listener,
    model_binding: str,
    error_types: tuple[type[BaseException], ...],
    pre_args=None,
    post_listener=None,
    after_recheck=None,
) -> dict:
    """Run the cross-OS read-only process identity verification pipeline."""
    endpoint = config["endpoint"]
    pid, expected = endpoint["server_pid"], endpoint["process_start_ticks"]
    if get_start_ticks(pid) != expected:
        raise PreflightError("service_process_identity_changed")
    try:
        ctx = open_process(pid)
        if not match_exe(ctx, engine):
            raise PreflightError("service_binary_mismatch")
        pre_state = pre_args(ctx, pid, expected) if pre_args is not None else None
        args = read_args(ctx, pid)
        sanitized = sanitized_arguments(args)
        if sanitized != config["engine"]["startup_args"]:
            raise PreflightError("service_startup_arguments_mismatch")
        debug = config["engine"].get("slots_debug") is True
        if debug and not has_slots_debug(ctx):
            raise PreflightError("service_slots_debug_environment_mismatch")
        verify_model_argument(args, read_cwd(ctx), model)
        extra = dict(check_listener(ctx, pid, pre_state))
        if post_listener is not None:
            extra.update(post_listener(ctx, pid, debug))
        if get_start_ticks(pid) != expected:
            raise PreflightError("service_process_identity_changed")
        if after_recheck is not None:
            extra.update(after_recheck(ctx, pid))
        return {
            "pid": pid,
            "start_ticks": expected,
            "binary": "verified",
            "model_mapping": "not_observed",
            "model_binding": model_binding,
            "endpoint": "verified",
            "startup_args": sanitized,
            **extra,
        }
    except error_types as exc:
        raise PreflightError("service_identity_unreadable") from exc
