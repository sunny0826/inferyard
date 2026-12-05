"""Concrete family launch descriptions, with observed LM Studio daemon identity."""

import platform
from importlib.resources import files
from pathlib import Path

from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES
from inferyard.platforms.local_engines.detect_polystrata import resolve_polystrata_server_script
from inferyard.platforms.local_engines.startup import normalize_legacy_startup_args
from inferyard.provisioning.preparation_io import PreparationError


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
                "/usr/sbin/system_profiler",
                "-json",
                "-detailLevel",
                "mini",
                "-timeout",
                "5",
                "SPDisplaysDataType",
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
        gpu = device_macos.displays(raw, unified_memory=True)
        return not any(
            d.get("metal_supported") is True and str(d.get("name") or "").startswith("Apple")
            for d in gpu.get("devices", ())
        )
    gpu = device_macos.apple_gpu_snapshot(unified_memory=True)
    if gpu.get("status") == "observed":
        return not any(
            d.get("metal_supported") is True and str(d.get("name") or "").startswith("Apple")
            for d in gpu.get("devices", ())
        )
    return gpu.get("reason") == "no_accelerator_devices"


def startup(
    installation,
    model,
    served_model,
    context,
    port,
    service_pid=None,
    *,
    polystrata_config=None,
    standalone=False,
    backend=None,
):
    family = installation["family"]
    network = ["--host", "127.0.0.1", "--port", str(port)]
    cwd = installation["working_directory"]
    if family in STRATA_SERVER_FAMILIES:
        if polystrata_config is None:
            raise PreparationError("polystrata_config_required")
        server_py = resolve_polystrata_server_script(Path(cwd)) or (
            Path(cwd) / "serve" / "server.py"
        )
        return [
            str(server_py),
            "--engine",
            "strata",
            "--config",
            str(polystrata_config),
            *network,
        ], cwd
    if family == "lmstudio":
        if standalone:
            raise PreparationError("serve_family_unsupported")
        if service_pid is None:
            raise PreparationError("local_engine_lmstudio_background_pid_required")
        from inferyard.platforms.engine_fit_macos import service_process_state, psutil_module

        state = service_process_state(service_pid, psutil_module())
        if service_process_state(service_pid, psutil_module()) != state:
            raise PreparationError("service_identity_changed")
        return state[1], str(state[4])
    if family == "llama-cpp":
        ngl = "0" if backend == "cpu" else "99"
        if standalone:
            if ngl != "0" and platform.system() != "Darwin":
                # Discrete GPUs let llama.cpp --fit spill layers to host RAM; Metal stays pinned.
                ngl = "auto"
            return [
                "-m",
                str(model),
                "-ngl",
                ngl,
                "-c",
                str(context),
                "--metrics",
                "--alias",
                served_model,
                *network,
            ], cwd
        return [
            "-m",
            str(model),
            "-ngl",
            ngl,
            "-c",
            str(context),
            "-np",
            "1",
            "--metrics",
            "--no-context-shift",
            "--alias",
            served_model,
            *network,
        ], cwd
    if family == "ninfer":
        if not standalone:
            raise PreparationError("local_engine_family_unsupported")
        from inferyard.platforms.ninfer_metadata import inspect_ninfer_file

        has_mtp = bool(inspect_ninfer_file(model).get("has_mtp"))
        return [
            str(model),
            "--max-context",
            str(context),
            "--model-id",
            served_model,
            "--kv-dtype",
            "int8",
            *(["--spec", "mtp", "--draft-tokens", "4", "--adaptive-mtp"] if has_mtp else []),
            *network,
        ], cwd
    if family == "mlx-lm":
        if standalone:
            return ["-m", "mlx_lm.server", "--model", str(model), *network], cwd
        entry = str(files("inferyard").joinpath("data/local_engine/mlx_server.py"))
        prefix = [entry]
        args = ["--model", str(model), "--max-model-len", str(context)]
    elif family == "vllm":
        use_eager = backend == "cpu" or (
            standalone and backend is None and darwin_confirmed_no_metal()
        )
        prefix = ["-m", "vllm.entrypoints.openai.api_server"]
        args = [
            "--model",
            str(model),
            "--max-model-len",
            str(context),
            *([] if standalone else ["--max-num-seqs", "1"]),
            *(["--enforce-eager"] if use_eager else []),
            "--gpu-memory-utilization",
            "0.20",
        ]
    else:
        raise PreparationError("local_engine_family_unsupported")
    return [*prefix, *args, "--served-model-name", served_model, *network], cwd


def description(config, installation):
    engine = config["engine"]
    common = {
        "working_directory": engine["working_directory"],
        "environment": engine["environment"],
        "ownership": "operator",
    }
    if engine["family"] == "lmstudio":
        return {
            "kind": "lmstudio",
            **common,
            "lms_executable": installation["executable"],
            "models_root": installation["models_root"],
            "background_argv": engine["startup_args"],
            "served_model": engine["served_model"],
            "requires_loaded_instance": True,
        }
    normalized_args = normalize_legacy_startup_args(
        engine["family"], list(engine["startup_args"])
    )
    return {
        "kind": "direct_process",
        **common,
        "argv": [installation["executable"], *normalized_args],
    }
