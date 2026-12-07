"""Cross-platform read-only GPU (NVIDIA/AMD) and CPU instruction feature probes."""

from __future__ import annotations

import csv
import io
import json
import math
import os
import platform
import re
import shutil
import subprocess
import time
from copy import deepcopy
from pathlib import Path

from inferyard.contracts.json_digest import JSONRecord
from inferyard.platforms.device_gpu_windows import (
    amd_windows_snapshot as _win_amd_snapshot, windows_cpu_features as _windows_cpu_features,
)

_NVIDIA_BASE_QUERY = (
    "index,name,driver_version,memory.total,memory.free,utilization.gpu,temperature.gpu,power.draw"
)
_NVIDIA_EXTENDED_QUERY = _NVIDIA_BASE_QUERY + ",compute_cap"
_COMPUTE_CAP_RE = re.compile(r"^\d+\.\d+$")
_NVIDIA_TTL_SECONDS = 5.0
_NVIDIA_CACHE: tuple[tuple[int, int, str | None], float, dict] | None = None

_AMD_PCI_ARCH = {
    "0x73bf": "gfx1030", "0x73df": "gfx1031", "0x744c": "gfx1100", "0x7448": "gfx1100",
    "0x747e": "gfx1101", "0x7480": "gfx1102", "0x7550": "gfx1201", "0x7590": "gfx1200",
    "0x1586": "gfx1151",
}


def _unavail(reason: str) -> dict:
    return {"status": "unavailable", "reason": reason, "devices": []}


def _no_window_flags() -> int:
    return getattr(subprocess, "CREATE_NO_WINDOW", 0) if os.name == "nt" else 0


def _read_text(path: Path) -> str | None:
    try:
        return path.read_text(encoding="utf-8", errors="replace").strip()
    except OSError:
        return None


def _bounded_int(raw: str | None, minimum: int) -> int | None:
    if raw is None:
        return None
    try:
        value = int(raw.strip())
    except ValueError:
        return None
    return value if value >= minimum else None


def _parse_nvidia_rows(stdout: str, *, expect_compute_cap: bool) -> list[dict]:
    expected_cols = 9 if expect_compute_cap else 8
    devices: list[dict] = []
    for row in csv.reader(io.StringIO(stdout)):
        if len(row) != expected_cols:
            raise ValueError("invalid_nvidia_query")
        values = [cell.strip() for cell in row]
        missing: dict[str, str] = {}

        def number(cell: str, field: str, *, required: bool = False, missing: dict = missing):
            try:
                value = float(cell)
                if not math.isfinite(value) or (value < 0 and field != "temperature_c"):
                    raise ValueError
                if field == "utilization_percent" and value > 100:
                    raise ValueError
                return value
            except ValueError:
                if required:
                    raise ValueError("invalid_nvidia_query") from None
                missing[field] = "not_reported" if "N/A" in cell or "Not Supported" in cell else "invalid_output"
                return None

        total = int(number(values[3], "memory_total_bytes", required=True) * 1024**2)
        free = int(number(values[4], "memory_free_bytes", required=True) * 1024**2)
        index = int(values[0])
        if index < 0 or not values[1] or total <= 0 or free > total:
            raise ValueError("invalid_nvidia_query")

        compute_cap: str | None = None
        if expect_compute_cap and _COMPUTE_CAP_RE.fullmatch(values[8]):
            compute_cap = values[8]
        elif expect_compute_cap:
            raw_cap = values[8]
            missing["compute_capability"] = (
                "not_reported" if not raw_cap or "N/A" in raw_cap or "Not Supported" in raw_cap else "invalid_output"
            )
        else:
            missing["compute_capability"] = "not_reported"

        devices.append(
            {
                "index": index, "vendor": "nvidia", "name": values[1], "driver_version": values[2],
                "compute_capability": compute_cap, "memory_kind": "dedicated",
                "memory_total_bytes": total, "memory_free_bytes": free,
                "utilization_percent": number(values[5], "utilization_percent"),
                "temperature_c": number(values[6], "temperature_c"),
                "power_w": number(values[7], "power_w"), "missing": missing,
            }
        )
    if not devices:
        raise ValueError("no_nvidia_devices")
    return devices


def _query_nvidia_smi(executable: str) -> dict:
    try:
        for query, expect_cap in ((_NVIDIA_EXTENDED_QUERY, True), (_NVIDIA_BASE_QUERY, False)):
            result = subprocess.run(
                [executable, "--query-gpu=" + query, "--format=csv,noheader,nounits"],
                capture_output=True, text=True, timeout=8, creationflags=_no_window_flags(),
            )
            if result.returncode == 0:
                return {
                    "status": "observed", "source": "nvidia-smi",
                    "devices": _parse_nvidia_rows(result.stdout, expect_compute_cap=expect_cap),
                }
        raise ValueError("nvidia_driver_query_failed")
    except subprocess.TimeoutExpired:
        return _unavail("probe_timeout")
    except OSError, UnicodeError, ValueError, OverflowError:
        return _unavail("nvidia_driver_query_failed")


def find_nvidia_smi() -> str | None:
    if found := shutil.which("nvidia-smi"):
        return found
    if platform.system() != "Windows":
        return None
    sys_root = Path(os.environ.get("SystemRoot", r"C:\Windows"))
    prog_files = Path(os.environ.get("ProgramFiles", r"C:\Program Files"))
    for candidate in (
        sys_root / "System32" / "nvidia-smi.exe",
        prog_files / "NVIDIA Corporation" / "NVSMI" / "nvidia-smi.exe",
    ):
        if candidate.is_file():
            return str(candidate)
    return None


def nvidia_snapshot() -> JSONRecord:
    global _NVIDIA_CACHE
    executable = find_nvidia_smi()
    key = (id(subprocess.run), id(shutil.which), executable)
    now = time.monotonic()
    if _NVIDIA_CACHE is not None and _NVIDIA_CACHE[0] == key and (now - _NVIDIA_CACHE[1]) < _NVIDIA_TTL_SECONDS:
        return deepcopy(_NVIDIA_CACHE[2])
    res = _unavail("nvidia_smi_not_found") if executable is None else _query_nvidia_smi(executable)
    _NVIDIA_CACHE = (key, now, res)
    return deepcopy(res)


def _normalize_pci_bus(raw: str | None) -> str | None:
    if not isinstance(raw, str):
        return None
    match = re.fullmatch(r"(?:([0-9a-f]{4}):)?([0-9a-f]{2}:[0-9a-f]{2}\.[0-9a-f])", raw.strip().lower())
    return f"{match.group(1) or '0000'}:{match.group(2)}" if match else None


def _sysfs_pci_bus(dev: Path) -> str | None:
    for line in (_read_text(dev / "uevent") or "").splitlines():
        key, sep, value = line.partition("=")
        if sep and key.strip() == "PCI_SLOT_NAME" and (bus := _normalize_pci_bus(value)):
            return bus
    try:
        return _normalize_pci_bus(dev.resolve(strict=False).name)
    except OSError:
        return None


def _rocm_smi_names_by_bus() -> dict[str, str]:
    if (executable := shutil.which("rocm-smi")) is None:
        return {}
    try:
        result = subprocess.run(
            [executable, "--showbus", "--showproductname", "--json"],
            capture_output=True, text=True, timeout=5,
        )
        data = json.loads(result.stdout) if result.returncode == 0 else None
        if not isinstance(data, dict):
            return {}
        names: dict[str, str] = {}
        for value in data.values():
            if not isinstance(value, dict) or (bus := _normalize_pci_bus(value.get("PCI Bus"))) is None:
                continue
            name = value.get("Card Series") or value.get("Card Model") or value.get("Market Name") or ""
            if isinstance(name, str) and name.strip():
                names[bus] = name.strip()
        return names
    except (OSError, subprocess.TimeoutExpired, ValueError, TypeError):
        return {}


def amd_linux_snapshot(
    sysfs_root: Path | None = None, *, rocm_names: dict[str, str] | None = None
) -> dict:
    drm_dir = (Path(sysfs_root) if sysfs_root is not None else Path("/sys")) / "class" / "drm"
    try:
        if not drm_dir.is_dir():
            return _unavail("drm_sysfs_unavailable")
        cards = sorted(p for p in drm_dir.iterdir() if p.name.startswith("card") and p.name[4:].isdigit())
    except OSError:
        return _unavail("drm_sysfs_unreadable")
    resolved_rocm = rocm_names
    devices: list[dict] = []
    for card in cards:
        dev = card / "device"
        if (_read_text(dev / "vendor") or "").lower() != "0x1002":
            continue
        if resolved_rocm is None:
            resolved_rocm = _rocm_smi_names_by_bus() if sysfs_root is None else {}
        pci_id = (_read_text(dev / "device") or "").lower() or None
        pci_bus = _sysfs_pci_bus(dev)
        arch_family = _AMD_PCI_ARCH.get(pci_id) if pci_id else None
        total = _bounded_int(_read_text(dev / "mem_info_vram_total"), 1)
        used = _bounded_int(_read_text(dev / "mem_info_vram_used"), 0)
        free = total - used if total is not None and used is not None and used <= total else None
        missing = {
            k: "not_reported"
            for k, v in (
                ("pci_device_id", pci_id), ("memory_total_bytes", total),
                ("memory_free_bytes", free), ("arch_family", arch_family),
            )
            if v is None
        }
        product_name = (resolved_rocm.get(pci_bus) if pci_bus else None) or _read_text(dev / "product_name")
        devices.append(
            {
                "index": int(card.name[4:]), "vendor": "amd",
                "name": product_name or (f"AMD Radeon ({pci_id})" if pci_id else "AMD Radeon GPU"),
                "pci_device_id": pci_id, "arch_family": arch_family,
                "memory_kind": "dedicated" if total is not None else "unmeasured",
                "memory_total_bytes": total, "memory_free_bytes": free, "missing": missing,
            }
        )
    return {"status": "observed", "source": "sysfs_drm", "devices": devices} if devices else _unavail("no_amd_devices")


def amd_windows_snapshot(*, winreg_mod=None, allow_powershell: bool = True) -> dict:
    return _win_amd_snapshot(_AMD_PCI_ARCH, winreg_mod=winreg_mod, allow_powershell=allow_powershell)


_DEFAULT_AMD_WINDOWS = amd_windows_snapshot


def detect_gpus(system: str) -> dict:
    nv = nvidia_snapshot()
    nv_ok = nv.get("status") == "observed" and bool(nv.get("devices"))
    if system == "Linux":
        amd = amd_linux_snapshot()
    elif system == "Windows":
        amd = amd_windows_snapshot(allow_powershell=not nv_ok) if amd_windows_snapshot is _DEFAULT_AMD_WINDOWS else amd_windows_snapshot()
    else:
        amd = _unavail("unsupported_platform")
    amd_ok = amd.get("status") == "observed" and bool(amd.get("devices"))
    if nv_ok and amd_ok:
        return {"status": "observed", "source": f"{nv['source']}+{amd['source']}", "devices": [*nv["devices"], *amd["devices"]]}
    if nv_ok or amd_ok:
        winner, other, other_name = (nv, amd, "amd") if nv_ok else (amd, nv, "nvidia")
        out = dict(winner)
        if other.get("reason"):
            out["vendor_reasons"] = {other_name: other["reason"]}
        return out
    vendor_reasons = {k: v["reason"] for k, v in (("nvidia", nv), ("amd", amd)) if v.get("reason")}
    result = _unavail(nv.get("reason", "not_measured"))
    if vendor_reasons:
        result["vendor_reasons"] = vendor_reasons
    return result


def _missing_features(source: str, reason: str) -> tuple[dict, str, dict]:
    return {"avx2": None, "avx512": None}, source, {"avx2": reason, "avx512": reason}


def _linux_cpu_features(cpuinfo_path: Path | None = None) -> tuple[dict, str, dict]:
    for line in (_read_text(cpuinfo_path or Path("/proc/cpuinfo")) or "").splitlines():
        key, sep, value = line.partition(":")
        if sep and key.strip() == "flags":
            flags = set(value.split())
            return {"avx2": "avx2" in flags, "avx512": "avx512f" in flags}, "/proc/cpuinfo:flags", {}
    return _missing_features("/proc/cpuinfo:flags", "not_reported")


def _macos_cpu_features() -> tuple[dict, str, dict]:
    if platform.machine().lower() in ("arm64", "aarch64"):
        return _missing_features("platform.machine", "not_applicable_arm64")
    from inferyard.platforms.macos_native import cached_sysctl_int

    features: dict[str, bool | None] = {}
    missing: dict[str, str] = {}
    for name, key in (("avx2", "hw.optional.avx2_0"), ("avx512", "hw.optional.avx512f")):
        val = cached_sysctl_int(key)
        features[name] = (val == 1) if val in (0, 1) else None
        if features[name] is None:
            missing[name] = "not_reported"
    return features, "sysctl:hw.optional", missing


def cpu_features_snapshot(system: str) -> tuple[dict, str, dict]:
    if system == "Linux":
        return _linux_cpu_features()
    if system == "Darwin":
        return _macos_cpu_features()
    if system == "Windows":
        return _windows_cpu_features()
    return _missing_features("not_measured", "unsupported_platform")
