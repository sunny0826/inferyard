"""Read-only preflight checks and log sanitization for managed PolyStrata setup."""

from __future__ import annotations

from collections.abc import Callable
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess

from inferyard.platforms.device_gpu import cpu_features_snapshot, detect_gpus
from inferyard.platforms.local_engines.detect_polystrata import (
    find_polystrata_engine_binaries,
    pick_venv_python,
)
from inferyard.provisioning.http_client import validate_proxy_origin
from inferyard.provisioning.polystrata_archive import has_extracted_polystrata_files
from inferyard.provisioning.polystrata_preflight_checks import (
    _DEFAULT_RUNTIME_DISK_BYTES,
    _RESUME_RUNTIME_DISK_BYTES,
    GIB,
    _check_credentialed_env_urls,
    _detect_sibling_migration_risk,
    _disk_free_bytes,
    _estimate_model_disk_bytes,
    _resolve_macos_gguf_choice,
    _validate_gguf_path,
    disk_blocker,
    make_blocker,
    raise_preflight_blockers,
)
from inferyard.provisioning.polystrata_python import (
    is_supported_python_version,
    probe_python_version,
    resolve_polystrata_venv_creator,
)
from inferyard.provisioning.preparation_io import (
    PreparationError,
    linked,
    native_platform,
    validate_positive_timeout,
)

_MIN_MACOS = (15, 0)
_MIN_NVIDIA_DRIVER_MAJOR = 580
_SUPPORTED_PLATFORMS = frozenset({("Darwin", "arm64"), ("Linux", "x64"), ("Windows", "x64")})
_VALID_BACKENDS = frozenset({"auto", "cuda", "hip", "metal"})
_VALID_MODEL_SOURCES = frozenset({"auto", "huggingface", "modelscope"})
_LINUX_SOURCE_BUILD_FAMILIES = frozenset(
    {
        "glm", "qwen36", "flint", "gemma4", "lfm25", "ornith",
        "tiel", "minicpmv", "clover", "ornith122", "deepseek", "kolibri",
    }
)
_VERSION_PART_RE = re.compile(r"\d+")
_NVCC_VER_RE = re.compile(r"release\s+(\d+)\.(\d+)", re.IGNORECASE)
_ANSI_RE = re.compile(r"\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))")
_LOG_REDACTIONS = (
    (re.compile(r"(https?://)([^/\s@]+@)", re.IGNORECASE), r"\1[REDACTED]@"),
    (re.compile(r"\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{6,}", re.IGNORECASE), r"\1 [REDACTED]"),
    (re.compile(r"\b(?:hf_|gh[pousr]_|github_pat_|sk-)[A-Za-z0-9_-]{8,}"), "[REDACTED]"),
    (re.compile(r"(--api-key(?:\s+|=))([^\s\"']+)", re.IGNORECASE), r"\1[REDACTED]"),
    (
        re.compile(
            r"\b(api[_-]?key|access[_-]?token|auth[_-]?token|hf[_-]?token|token)\s*[:=]\s*([^\s,;\"']{6,})",
            re.IGNORECASE,
        ),
        r"\1=[REDACTED]",
    ),
)


def sanitize_log_line(line: str) -> str:
    """Strip ANSI escape sequences, control characters, and credential patterns."""
    cleaned = _ANSI_RE.sub("", line)
    for pattern, repl in _LOG_REDACTIONS:
        cleaned = pattern.sub(repl, cleaned)
    return "".join(ch for ch in cleaned if ch == "\t" or (ord(ch) >= 32 and ord(ch) != 127))


def _parse_version(raw: str | None) -> tuple[int, ...] | None:
    if not isinstance(raw, str) or not raw.strip():
        return None
    parts = _VERSION_PART_RE.findall(raw.strip())
    return tuple(int(part) for part in parts[:3]) if parts else None


def _default_xcode_clt_check() -> bool:
    try:
        res = subprocess.run(
            ["xcode-select", "-p"], capture_output=True, text=True, timeout=10, check=False
        )
    except (OSError, subprocess.SubprocessError):
        return False
    clt_path = res.stdout.strip()
    return res.returncode == 0 and bool(clt_path) and Path(clt_path).is_dir()


def _find_nvcc() -> Path | None:
    if found := shutil.which("nvcc"):
        return Path(found)
    for base in (Path("/usr/local"), Path("/opt")):
        if not base.is_dir():
            continue
        try:
            for child in sorted(base.iterdir(), reverse=True):
                if child.name.startswith("cuda") and (cand := child / "bin" / "nvcc").is_file():
                    return cand
        except OSError:
            pass
    return None


def _nvcc_version(nvcc_path: Path) -> tuple[int, int] | None:
    try:
        res = subprocess.run(
            [str(nvcc_path), "--version"], capture_output=True, text=True, timeout=10, check=False
        )
    except (OSError, subprocess.SubprocessError):
        return None
    if res.returncode != 0:
        return None
    match = _NVCC_VER_RE.search(res.stdout + "\n" + res.stderr)
    return (int(match.group(1)), int(match.group(2))) if match else None


def _default_linux_build_tools_check(
    *, need_nvcc: bool, min_cuda: tuple[int, int] = (12, 0)
) -> list[str]:
    missing = ["g++"] if shutil.which("g++") is None else []
    if need_nvcc:
        nvcc_path = _find_nvcc()
        if nvcc_path is None:
            missing.append("nvcc")
        elif (ver := _nvcc_version(nvcc_path)) is None or ver < min_cuda:
            missing.append(f"nvcc>={min_cuda[0]}.{min_cuda[1]}")
    return missing


def _check_gpu_and_build_tools(
    system: str,
    backend: str | None,
    family: str | None,
    gpu_probe: Callable[[str], dict] | None,
    build_tools_check: Callable[[bool], list[str]] | None,
) -> list[dict]:
    if system not in ("Linux", "Windows"):
        return []
    devices = ((gpu_probe or detect_gpus)(system) or {}).get("devices") or []
    nvidia = [d for d in devices if str(d.get("vendor", "")).lower() == "nvidia"]
    amd = [d for d in devices if str(d.get("vendor", "")).lower() == "amd"]

    if backend == "cuda" and not nvidia:
        return [make_blocker("polystrata_nvidia_gpu_missing", "CUDA backend requested, but no NVIDIA GPU was detected.")]
    if backend == "hip" and not amd:
        return [make_blocker("polystrata_amd_gpu_missing", "HIP backend requested, but no supported AMD GPU was detected.")]
    if backend in (None, "auto") and not nvidia and not amd:
        return [make_blocker("polystrata_gpu_missing", "No supported NVIDIA or AMD GPU was detected for PolyStrata.")]

    blockers: list[dict] = []
    using_cuda = backend == "cuda" or (backend != "hip" and bool(nvidia))
    using_hip = backend == "hip" or (backend != "cuda" and not nvidia and bool(amd))
    if using_cuda:
        majors = [v[0] for d in nvidia if (v := _parse_version(d.get("driver_version")))]
        if not majors:
            blockers.append(make_blocker("polystrata_nvidia_driver_unverified", "NVIDIA GPU driver version could not be verified."))
        elif max(majors) < _MIN_NVIDIA_DRIVER_MAJOR:
            blockers.append(
                make_blocker(
                    "polystrata_nvidia_driver_too_old",
                    f"NVIDIA driver {max(majors)} is below the required {_MIN_NVIDIA_DRIVER_MAJOR}+ for PolyStrata CUDA 13.",
                )
            )

    if system == "Linux":
        ccs = [cc for d in nvidia if (cc := _parse_version(str(d.get("compute_capability") or "")))]
        min_cuda = (12, 8) if any(cc >= (12, 0) for cc in ccs) else (12, 0)
        needs_cuda_build = using_cuda and (
            (family or "").strip().lower() in _LINUX_SOURCE_BUILD_FAMILIES or any(cc < (7, 5) for cc in ccs)
        )
        if using_hip or needs_cuda_build:
            checker = build_tools_check or (
                lambda need_nvcc: _default_linux_build_tools_check(need_nvcc=need_nvcc, min_cuda=min_cuda)
            )
            if missing := checker(needs_cuda_build):
                blockers.append(
                    make_blocker(
                        "polystrata_build_tools_missing",
                        f"Missing Linux build tools required to compile PolyStrata without interactive sudo: {', '.join(missing)}.",
                        fix_command="sudo apt install build-essential" if "g++" in missing else None,
                    )
                )
    return blockers


def run_polystrata_preflight(
    out: Path,
    data_dir: Path,
    *,
    engine_only: bool = False,
    prebuilt_source: str | None = None,
    family: str | None = None,
    model: str | None = None,
    context: int | None = None,
    backend: str | None = None,
    model_source: str | None = None,
    gguf_path: Path | None = None,
    proxy_origin: str | None = None,
    timeout_seconds: float = 3600,
    resume: bool = False,
    platform_info: tuple[str, str] | None = None,
    macos_version: str | None = None,
    xcode_clt_check: Callable[[], bool] | None = None,
    linux_venv_check: Callable[[str], bool] | None = None,
    gpu_probe: Callable[[str], dict] | None = None,
    build_tools_check: Callable[[bool], list[str]] | None = None,
    cpu_features_probe: Callable[[str], tuple[dict, str, dict]] | None = None,
    disk_usage_fn=shutil.disk_usage,
    venv_python: str | None = None,
    env: dict[str, str] | None = None,
) -> dict:
    """Validate prerequisites read-only; raise PreparationError with structured blockers on failure."""
    validate_proxy_origin(proxy_origin)
    validate_positive_timeout(timeout_seconds, reason="invalid_input")
    if context is not None and (type(context) is not int or not 1 <= context <= 524288):
        raise PreparationError("invalid_input")
    if backend is not None and backend not in _VALID_BACKENDS:
        raise PreparationError("invalid_input")
    if model_source is not None and model_source not in _VALID_MODEL_SOURCES:
        raise PreparationError("invalid_input")
    if os.path.lexists(data_dir) and (linked(data_dir) or not data_dir.is_dir()):
        raise PreparationError("invalid_input")
    if engine_only and resume and os.path.lexists(out) and (linked(out) or not out.is_dir()):
        raise PreparationError("output_exists")

    if platform_info is None:
        system, arch = native_platform()
    else:
        system, raw_arch = platform_info
        arch = {"x86_64": "x64", "AMD64": "x64", "aarch64": "arm64"}.get(raw_arch, raw_arch)

    resolved_family, resolved_model = family, model
    blockers: list[dict] = []
    if (system, arch) not in _SUPPORTED_PLATFORMS:
        blockers.append(
            make_blocker(
                "polystrata_platform_unsupported",
                f"PolyStrata managed setup does not support {system}/{arch}.",
            )
        )
    elif backend is not None and backend != "auto":
        if system == "Darwin" and backend != "metal":
            blockers.append(
                make_blocker(
                    "polystrata_backend_unsupported",
                    f"Backend '{backend}' is not supported on macOS (use metal or auto).",
                )
            )
        elif system != "Darwin" and backend == "metal":
            blockers.append(
                make_blocker(
                    "polystrata_backend_unsupported",
                    "Metal backend is only supported on Apple Silicon macOS.",
                )
            )

    blockers.extend(_check_credentialed_env_urls(dict(os.environ) if env is None else env))
    if not engine_only:
        blockers.extend(_detect_sibling_migration_risk(out, data_dir))
        if gguf_path is not None:
            gguf_blockers = _validate_gguf_path(gguf_path)
            blockers.extend(gguf_blockers)
            if not gguf_blockers and system == "Darwin":
                resolved_family, resolved_model, match_blockers = _resolve_macos_gguf_choice(
                    gguf_path, family, model
                )
                blockers.extend(match_blockers)

    if system == "Darwin" and arch == "arm64":
        raw_ver = macos_version if macos_version is not None else platform.mac_ver()[0]
        if (parsed_ver := _parse_version(raw_ver)) is None or parsed_ver < _MIN_MACOS:
            blockers.append(
                make_blocker(
                    "polystrata_macos_too_old",
                    "macOS 15.0 or newer is required for PolyStrata Metal.",
                )
            )
        if not engine_only and not (xcode_clt_check or _default_xcode_clt_check)():
            blockers.append(
                make_blocker(
                    "polystrata_xcode_clt_missing",
                    "Xcode Command Line Tools are required to build PolyStrata on macOS.",
                    fix_command="xcode-select --install",
                )
            )

    if engine_only:
        existing_bins = (
            find_polystrata_engine_binaries(out, platform_system=system)
            if (resume and out.is_dir())
            else {}
        )
        if not prebuilt_source and not existing_bins:
            blockers.append(
                make_blocker(
                    "local_engine_polystrata_engine_missing",
                    "Engine-only PolyStrata setup requires --prebuilt-source.",
                )
            )

    reusable_venv = False
    resolved_creator = None
    if (
        resume
        and venv_python is None
        and os.path.lexists(out)
        and not linked(out)
        and (engine_only or (out / ".inferyard-runtime.json").is_file())
        and (out / ".venv" / "pyvenv.cfg").is_file()
        and not linked(out / ".venv")
    ):
        existing_py = pick_venv_python(out / ".venv", platform_system=system)
        if existing_py is not None and is_supported_python_version(
            probe_python_version(str(existing_py))
        ):
            reusable_venv = True
    if (system, arch) in _SUPPORTED_PLATFORMS and not reusable_venv:
        resolved_creator, py_blockers = resolve_polystrata_venv_creator(
            system=system, venv_python=venv_python, env=env, venv_check=linux_venv_check
        )
        blockers.extend(py_blockers)

    blockers.extend(
        _check_gpu_and_build_tools(
            system,
            backend,
            None if engine_only else resolved_family,
            gpu_probe,
            (lambda _n: []) if engine_only else build_tools_check,
        )
    )

    runtime_extracted = (
        resume and (out / ".inferyard-runtime.json").is_file() and has_extracted_polystrata_files(out)
    )
    runtime_needed = _RESUME_RUNTIME_DISK_BYTES if runtime_extracted else _DEFAULT_RUNTIME_DISK_BYTES
    out_free, out_dev = _disk_free_bytes(out, disk_usage_fn=disk_usage_fn)

    if engine_only:
        if out_free is not None and out_free < runtime_needed:
            blockers.append(
                disk_blocker(
                    out_free, runtime_needed,
                    f"Insufficient disk space: {out_free / GIB:.1f} GiB free, {runtime_needed / GIB:.1f} GiB required.",
                )
            )
        raise_preflight_blockers(blockers)
        return {
            "platform": system,
            "architecture": arch,
            "venv_creator_obj": resolved_creator,
            "reuse_existing_venv": reusable_venv,
        }

    avx512: bool | None = None
    if system in ("Linux", "Windows"):
        cpu_feats, _, _ = (cpu_features_probe or cpu_features_snapshot)(system)
        raw_avx512 = (cpu_feats or {}).get("avx512")
        avx512 = raw_avx512 if isinstance(raw_avx512, bool) else None
    model_needed, disk_estimate_exact = _estimate_model_disk_bytes(
        system=system, backend=backend, family=resolved_family, model=resolved_model,
        gguf_path=gguf_path, resume=resume, data_dir=data_dir, avx512=avx512,
    )
    fallback_hint = (
        " (conservative fallback because --family/--model were not specified; "
        "pass --family and --model for an exact requirement)"
        if not disk_estimate_exact and not resolved_family and not resolved_model and gguf_path is None
        else ""
    )
    data_free, data_dev = _disk_free_bytes(data_dir, disk_usage_fn=disk_usage_fn)
    if out_free is not None and data_free is not None and out_dev is not None and out_dev == data_dev:
        combined = runtime_needed + model_needed
        if out_free < combined:
            blockers.append(
                disk_blocker(
                    out_free, combined,
                    f"Insufficient free disk space: {out_free / GIB:.1f} GiB available, "
                    f"at least {combined / GIB:.1f} GiB required.{fallback_hint}",
                )
            )
    else:
        if out_free is not None and out_free < runtime_needed:
            blockers.append(
                disk_blocker(
                    out_free, runtime_needed,
                    f"Insufficient disk space at --out: {out_free / GIB:.1f} GiB available, "
                    f"at least {runtime_needed / GIB:.1f} GiB required.",
                )
            )
        if data_free is not None and data_free < model_needed:
            blockers.append(
                disk_blocker(
                    data_free, model_needed,
                    f"Insufficient disk space at --data-dir: {data_free / GIB:.1f} GiB available, "
                    f"at least {model_needed / GIB:.1f} GiB required.{fallback_hint}",
                )
            )

    raise_preflight_blockers(blockers)
    return {
        "platform": system,
        "architecture": arch,
        "resolved_family": resolved_family,
        "resolved_model": resolved_model,
        "venv_creator": resolved_creator.to_dict() if resolved_creator else None,
        "reuse_existing_venv": reusable_venv,
        "out_free_bytes": out_free,
        "data_free_bytes": data_free,
        "runtime_required_bytes": runtime_needed,
        "model_required_bytes": model_needed,
        "disk_estimate_exact": disk_estimate_exact,
        "blockers": [],
    }
