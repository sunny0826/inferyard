"""Concrete family launch descriptions."""

from __future__ import annotations

import platform
from dataclasses import dataclass
from importlib.resources import files
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES
from inferyard.platforms.local_engines.detect_polystrata import resolve_polystrata_server_script
from inferyard.platforms.local_engines.startup import normalize_legacy_startup_args
from inferyard.platforms.local_engines.strata_layout import is_python_binary_name
from inferyard.provisioning.preparation_io import PreparationError

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


def _has_apple_metal(gpu: dict) -> bool:
    return any(
        d.get("metal_supported") is True and str(d.get("name") or "").startswith("Apple")
        for d in gpu.get("devices", ())
    )


def darwin_confirmed_no_metal() -> bool:
    if platform.system() != "Darwin":
        return False
    from inferyard.contracts.validation import strict_json_loads
    from inferyard.platforms import device_macos

    arm64 = device_macos.arm64_capable()
    if arm64 is None:
        return False
    if arm64 is False:
        return True
    if not device_macos.is_default_query():
        raw, reason = device_macos.query(
            [
                "/usr/sbin/system_profiler", "-json", "-detailLevel", "mini",
                "-timeout", "5", "SPDisplaysDataType",
            ],
            timeout=6,
        )
        if reason is not None or not raw:
            return False
        try:
            data = strict_json_loads(raw)
        except (TypeError, ValueError):
            return False
        if not isinstance(data, dict) or not isinstance(data.get("SPDisplaysDataType"), list):
            return False
        return not _has_apple_metal(device_macos.displays(raw, unified_memory=True))
    gpu = device_macos.apple_gpu_snapshot(unified_memory=True)
    if gpu.get("status") == "observed":
        return not _has_apple_metal(gpu)
    return gpu.get("reason") == "no_accelerator_devices"


@dataclass(frozen=True, slots=True)
class StartupOptions:
    """Optional per-family overrides for local engine startup argument generation."""

    polystrata_config: Path | None = None
    omlx_base_path: Path | None = None
    standalone: bool = False
    backend: str | None = None


def _startup_strata(cwd: str, network: list[str], options: StartupOptions) -> list[str]:
    if options.polystrata_config is None:
        raise PreparationError("polystrata_config_required")
    server_py = resolve_polystrata_server_script(Path(cwd)) or (Path(cwd) / "serve" / "server.py")
    return [str(server_py), "--engine", "strata", "--config", str(options.polystrata_config), *network]


def _startup_omlx(
    installation: JSONRecord, model: str | Path, network: list[str], options: StartupOptions
) -> list[str]:
    exe_name = Path(str(installation.get("executable") or "")).name.lower()
    prefix = ["-m", "omlx.cli", "serve"] if is_python_binary_name(exe_name) else ["serve"]
    base_args = ["--base-path", str(options.omlx_base_path)] if options.omlx_base_path is not None else []
    mode_args = [] if options.standalone else ["--headless", "--max-concurrent-requests", "1", "--no-cache"]
    return [*prefix, "--model-dir", str(model), *network, *base_args, *mode_args]


def _startup_llama_cpp(
    model: str | Path, served_model: str, context: int, network: list[str], options: StartupOptions
) -> list[str]:
    ngl = (
        "0"
        if options.backend == "cpu"
        else ("auto" if options.standalone and platform.system() != "Darwin" else "99")
    )
    extra = ["--metrics"] if options.standalone else ["-np", "1", "--metrics", "--no-context-shift"]
    return ["-m", str(model), "-ngl", ngl, "-c", str(context), *extra, "--alias", served_model, *network]


def _startup_ninfer(
    model: str | Path, served_model: str, context: int, network: list[str], options: StartupOptions
) -> list[str]:
    if not options.standalone:
        raise PreparationError("local_engine_family_unsupported")
    from inferyard.platforms.ninfer_metadata import inspect_ninfer_file

    has_mtp = bool(inspect_ninfer_file(model).get("has_mtp"))
    spec = ["--spec", "mtp", "--draft-tokens", "4", "--adaptive-mtp"] if has_mtp else []
    return [
        str(model), "--max-context", str(context), "--model-id", served_model,
        "--kv-dtype", "int8", *spec, *network,
    ]


def _startup_python_openai(
    family: str,
    model: str | Path,
    served_model: str,
    context: int,
    network: list[str],
    options: StartupOptions,
) -> list[str]:
    if family == "mlx-lm":
        if options.standalone:
            return ["-m", "mlx_lm.server", "--model", str(model), *network]
        prefix = [str(files("inferyard").joinpath("data/local_engine/mlx_server.py"))]
        args = ["--model", str(model), "--max-model-len", str(context)]
    else:
        use_eager = options.backend == "cpu" or (
            options.standalone and options.backend is None and darwin_confirmed_no_metal()
        )
        prefix = ["-m", "vllm.entrypoints.openai.api_server"]
        args = [
            "--model", str(model), "--max-model-len", str(context),
            *([] if options.standalone else ["--max-num-seqs", "1"]),
            *(["--enforce-eager"] if use_eager else []), "--gpu-memory-utilization", "0.40",
        ]
    return [*prefix, *args, "--served-model-name", served_model, *network]


def startup(
    installation: JSONRecord,
    model: str | Path,
    served_model: str,
    context: int,
    port: int,
    *,
    options: StartupOptions | None = None,
) -> tuple[list[str], str]:
    opts = options if options is not None else StartupOptions()
    family = str(installation["family"])
    network = ["--host", "127.0.0.1", "--port", str(port)]
    cwd = str(installation["working_directory"])
    if family in STRATA_SERVER_FAMILIES:
        return _startup_strata(cwd, network, opts), cwd
    if family == "omlx":
        return _startup_omlx(installation, model, network, opts), cwd
    if family == "llama-cpp":
        return _startup_llama_cpp(model, served_model, context, network, opts), cwd
    if family == "ninfer":
        return _startup_ninfer(model, served_model, context, network, opts), cwd
    if family in ("mlx-lm", "vllm"):
        return _startup_python_openai(family, model, served_model, context, network, opts), cwd
    raise PreparationError("local_engine_family_unsupported")


def description(config: JSONRecord, installation: JSONRecord) -> JSONRecord:
    engine = config["engine"]
    common = {
        "working_directory": engine["working_directory"], "environment": engine["environment"],
        "ownership": "operator",
    }
    normalized_args = normalize_legacy_startup_args(engine["family"], list(engine["startup_args"]))
    return {"kind": "direct_process", **common, "argv": [installation["executable"], *normalized_args]}
