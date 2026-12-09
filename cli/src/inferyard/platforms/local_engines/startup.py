"""Permissive startup validation preserving model/port binding and credential hygiene."""

from __future__ import annotations

from collections.abc import Sequence
from importlib.resources import files
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.contracts.engine_profiles import DIRECTORY_FAMILIES, STRATA_SERVER_FAMILIES
from inferyard.contracts.local_engines import parse_absolute_path
from inferyard.errors import PreflightError
from inferyard.platforms.engine_fit_entrypoints import (
    _options, reject_credential_arguments, skip_python_flags,
)
from inferyard.platforms.startup_arguments import argument_values

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


def _is_legacy_bootstrap_path(raw: str, *, bootstrap_path: str | None = None) -> bool:
    return (
        (bootstrap_path is not None and raw == bootstrap_path)
        or raw.endswith("/data/local_engine/bootstrap.py")
        or raw.endswith("\\data\\local_engine\\bootstrap.py")
    )


def normalize_legacy_startup_args(family: str, args: list[str]) -> list[str]:
    if family not in ("mlx-lm", "vllm"):
        return list(args)
    rest = args[skip_python_flags(args) :]
    if len(rest) < 2 or not _is_legacy_bootstrap_path(rest[0]) or rest[1] != family:
        return list(args)
    tail = rest[2:]
    if family == "mlx-lm":
        return [str(files("inferyard").joinpath("data/local_engine/mlx_server.py")), *tail]
    return ["-m", "vllm.entrypoints.openai.api_server", *tail]


def _optional_value(arguments, names):
    found = []
    for _index, _opt, value in argument_values(arguments, names):
        if value is None:
            raise PreflightError("local_engine_startup_parameter_ambiguous")
        found.append(value)
    if len(found) > 1:
        raise PreflightError("local_engine_startup_parameter_ambiguous")
    return found[0] if found else None


def _value(arguments, names):
    val = _optional_value(arguments, names)
    if val is None:
        raise PreflightError("local_engine_startup_parameter_ambiguous")
    return val


def validate_parameters(config: JSONRecord, arguments: Sequence[str]) -> None:
    family = config["engine"]["family"]
    if family in (*STRATA_SERVER_FAMILIES, "omlx"):
        return
    context_flags = {"llama-cpp": {"-c", "--ctx-size"}, "mlx-lm": {"--max-model-len"}, "vllm": {"--max-model-len"}}
    observed_ctx = _optional_value(arguments, context_flags[family])
    if observed_ctx is not None and observed_ctx != str(config["conditions"]["context_size"]):
        raise PreflightError("local_engine_context_argument_mismatch")


def _executable_matches(family: str, actual: Path, declared: Path) -> bool:
    if actual == declared.resolve():
        return True
    if family in DIRECTORY_FAMILIES or family in STRATA_SERVER_FAMILIES:
        from inferyard.platforms.local_engines.detect_polystrata import venv_base_python

        base_py = venv_base_python(declared)
        return (base_py is not None and actual == base_py) or "python" in actual.name.lower()
    return False


_OMLX_PROCESS_TITLE = "omlx-server"


def is_omlx_rewritten_argv(arguments: Sequence[str]) -> bool:
    """True when oMLX's setproctitle('omlx-server') overwrote argv (including trailing empty Darwin slots)."""
    return (
        bool(arguments)
        and arguments[0] == _OMLX_PROCESS_TITLE
        and all(arg == "" for arg in arguments[1:])
    )


def _comparable_startup_args(family: str, args: list[str]) -> list[str]:
    if family == "omlx":
        rest = args[skip_python_flags(args) :]
        stripped = _strip_omlx_entrypoint(rest)
        return ["serve", *stripped] if stripped is not None else list(args)
    return normalize_legacy_startup_args(family, args)


def _startup_args_match(
    family: str, arguments: Sequence[str], declared_args: Sequence[str]
) -> bool:
    if not arguments:
        return False
    if family == "omlx" and is_omlx_rewritten_argv(arguments):
        return True
    return _comparable_startup_args(family, list(arguments[1:])) == _comparable_startup_args(
        family, list(declared_args)
    )


def validate_startup(
    config: JSONRecord,
    declaration: JSONRecord,
    arguments: Sequence[str],
    executable: Path,
    cwd: Path,
) -> None:
    engine = config["engine"]
    family = str(engine["family"])
    if (
        family not in STRATA_SERVER_FAMILIES
        and engine["working_directory"] != declaration["working_directory"]
    ) or str(cwd) != str(Path(str(engine["working_directory"])).resolve()):
        raise PreflightError("local_engine_startup_mismatch")
    if not _executable_matches(family, executable, Path(str(declaration["executable"]))):
        raise PreflightError("local_engine_executable_mismatch")
    if not _startup_args_match(family, arguments, engine["startup_args"]):
        raise PreflightError("local_engine_startup_mismatch")
    validate_arguments(config)


def _strip_mlx_entrypoint(rest: list[str]) -> list[str] | None:
    if rest[:2] in (["-m", "mlx_lm.server"], ["-m", "mlx_lm"]):
        return rest[2:]
    if rest[0].endswith(".py"):
        return rest[1:]
    return None


def _strip_vllm_entrypoint(rest: list[str]) -> list[str] | None:
    if rest[:2] == ["-m", "vllm.entrypoints.openai.api_server"]:
        return rest[2:]
    if len(rest) >= 2 and Path(rest[0]).name == "vllm" and rest[1] == "serve":
        return rest[2:]
    return None


def _strip_omlx_entrypoint(rest: list[str]) -> list[str] | None:
    if not rest:
        return None
    if rest[:3] in (["-m", "omlx.cli", "serve"], ["-m", "omlx", "serve"]):
        return rest[3:]
    if rest[0] == "serve":
        return rest[1:]
    if len(rest) >= 2 and Path(rest[0]).name.lower() in ("omlx", "omlx-cli") and rest[1] == "serve":
        return rest[2:]
    return None


_ENTRYPOINT_STRIPPERS = {
    "mlx-lm": _strip_mlx_entrypoint,
    "vllm": _strip_vllm_entrypoint,
    "omlx": _strip_omlx_entrypoint,
}


def _strip_python_entrypoint(
    family: str, args: list[str], *, bootstrap_path: str | None = None
) -> list[str]:
    rest = args[skip_python_flags(args) :]
    if not rest:
        raise PreflightError("local_engine_entrypoint_mismatch")
    if len(rest) >= 2 and _is_legacy_bootstrap_path(rest[0], bootstrap_path=bootstrap_path):
        if rest[1] != family:
            raise PreflightError("local_engine_entrypoint_mismatch")
        return rest[2:]
    stripper = _ENTRYPOINT_STRIPPERS.get(family)
    stripped = stripper(rest) if stripper is not None else None
    if stripped is None:
        raise PreflightError("local_engine_entrypoint_mismatch")
    return stripped


def _require_same_abs_path(actual_raw: str, expected_raw: str, reason: str) -> None:
    actual, expected = parse_absolute_path(actual_raw), parse_absolute_path(expected_raw)
    if actual is None or expected is None or type(actual) is not type(expected) or actual != expected:
        raise PreflightError(reason)


def _validate_strata_arguments(engine: JSONRecord, args: list[str]) -> None:
    if len(args) < 3:
        raise PreflightError("local_engine_entrypoint_mismatch")
    server_path = parse_absolute_path(args[0])
    cwd_path = parse_absolute_path(engine.get("working_directory", ""))
    bad_server = (
        server_path is None
        or cwd_path is None
        or type(server_path) is not type(cwd_path)
        or not server_path.name.endswith(".py")
    )
    if bad_server:
        raise PreflightError("local_engine_entrypoint_mismatch")
    rest = args[1:]
    config_arg = _options(rest, model_options={"--config"}, reject_credentials=True)
    if _optional_value(rest, {"--engine"}) not in (None, "strata"):
        raise PreflightError("local_engine_entrypoint_mismatch")
    _require_same_abs_path(
        config_arg, engine.get("polystrata_config_path", ""), "local_engine_model_argument_mismatch"
    )


def _extract_directory_model(
    family: str, args: list[str], *, bootstrap_path: str | None
) -> str:
    tail = _strip_python_entrypoint(family, args, bootstrap_path=bootstrap_path)
    if family == "vllm" and tail and not tail[0].startswith("-"):
        reject_credential_arguments(tail[1:])
        return tail[0]
    model_opts = {"--model-dir"} if family == "omlx" else {"--model"}
    return _options(tail, model_options=model_opts, reject_credentials=True)


def validate_arguments(config: JSONRecord, *, bootstrap_path: str | None = None) -> None:
    """Validate startup model/config binding and credential hygiene without closed flag lists."""
    engine = config["engine"]
    family, args = engine["family"], list(engine["startup_args"])
    if family in STRATA_SERVER_FAMILIES:
        _validate_strata_arguments(engine, args)
        return
    if family in DIRECTORY_FAMILIES:
        model = _extract_directory_model(family, args, bootstrap_path=bootstrap_path)
    elif family == "llama-cpp":
        model = _options(args, model_options={"-m", "--model"}, reject_credentials=True)
    else:
        raise PreflightError("local_engine_direct_family_invalid")
    _require_same_abs_path(model, config["model"]["local_path"], "local_engine_model_argument_mismatch")
    validate_parameters(config, args)
