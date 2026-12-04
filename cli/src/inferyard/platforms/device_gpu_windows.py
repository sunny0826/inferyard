"""Windows Registry display-class GPU probe and CPU AVX feature check."""

from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
import sys

_DISPLAY_CLASS_KEY = r"SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}"
_WINDOWS_AVX_FEATURE_MIN_BUILD = 19041  # Windows 10 2004 (PF_AVX2 / PF_AVX512F)


def _no_window_flags() -> int:
    return getattr(subprocess, "CREATE_NO_WINDOW", 0) if os.name == "nt" else 0


def build_windows_amd_devices(rows: list[dict], amd_pci_arch: dict[str, str]) -> list[dict]:
    devices: list[dict] = []
    for idx, row in enumerate(rows):
        if not isinstance(row, dict):
            continue
        name = str(row.get("Name") or "").strip()
        pnp = str(row.get("PNPDeviceID") or "").upper()
        lower = name.lower()
        if "VEN_1002" not in pnp and "amd" not in lower and "radeon" not in lower:
            continue
        driver = str(row.get("DriverVersion") or "").strip() or None
        pci_match = re.search(r"DEV_([0-9A-F]{4})", pnp)
        pci_id = f"0x{pci_match.group(1).lower()}" if pci_match else None
        arch_family = amd_pci_arch.get(pci_id) if pci_id else None
        missing = {
            "memory_total_bytes": "windows_wmi_32bit_cap",
            "memory_free_bytes": "not_measured",
        }
        if driver is None:
            missing["driver_version"] = "not_reported"
        if pci_id is None:
            missing["pci_device_id"] = "not_reported"
        if arch_family is None:
            missing["arch_family"] = "not_reported"
        devices.append(
            {
                "index": idx,
                "vendor": "amd",
                "name": name or "AMD Radeon GPU",
                "driver_version": driver,
                "pci_device_id": pci_id,
                "arch_family": arch_family,
                "memory_kind": "unmeasured",
                "memory_total_bytes": None,
                "memory_free_bytes": None,
                "missing": missing,
            }
        )
    return devices


def parse_windows_amd_adapters(stdout: str, amd_pci_arch: dict[str, str]) -> list[dict]:
    if not stdout.strip():
        return []
    raw = json.loads(stdout)
    rows = raw if isinstance(raw, list) else [raw] if isinstance(raw, dict) else []
    return build_windows_amd_devices(rows, amd_pci_arch)


def _query_reg_str(winreg_mod, key_handle, value_name: str) -> str:
    try:
        value, _ = winreg_mod.QueryValueEx(key_handle, value_name)
    except OSError:
        return ""
    if isinstance(value, str):
        return value.strip()
    if isinstance(value, list):
        return " ".join(str(v) for v in value if isinstance(v, str)).strip()
    return ""


def read_winreg_display_adapters(winreg_mod=None) -> list[dict] | None:
    """Read display adapters from HKLM Control\\Class\\{4d36e968-...}; None if unavailable."""
    if winreg_mod is None:
        try:
            import winreg as winreg_mod  # type: ignore[import-not-found]
        except ImportError:
            return None
    try:
        with winreg_mod.OpenKey(winreg_mod.HKEY_LOCAL_MACHINE, _DISPLAY_CLASS_KEY) as root:
            rows: list[dict] = []
            idx = 0
            while idx < 256:
                try:
                    sub_name = winreg_mod.EnumKey(root, idx)
                except OSError:
                    break
                idx += 1
                if not (len(sub_name) == 4 and sub_name.isdigit()):
                    continue
                try:
                    with winreg_mod.OpenKey(root, sub_name) as sub:
                        desc = _query_reg_str(winreg_mod, sub, "DriverDesc")
                        pnp = (
                            _query_reg_str(winreg_mod, sub, "MatchingDeviceId")
                            or _query_reg_str(winreg_mod, sub, "ComponentId")
                        )
                        driver = _query_reg_str(winreg_mod, sub, "DriverVersion")
                except OSError:
                    continue
                if desc or pnp:
                    rows.append({"Name": desc, "DriverVersion": driver, "PNPDeviceID": pnp})
            return rows
    except OSError:
        return None


def amd_windows_snapshot(
    amd_pci_arch: dict[str, str],
    *,
    winreg_mod=None,
    allow_powershell: bool = True,
) -> dict:
    reg_rows = read_winreg_display_adapters(winreg_mod)
    if reg_rows is not None:
        devices = build_windows_amd_devices(reg_rows, amd_pci_arch)
        if not devices:
            return {"status": "unavailable", "reason": "no_amd_devices", "devices": []}
        return {"status": "observed", "source": "winreg_display_class", "devices": devices}
    if not allow_powershell:
        return {"status": "unavailable", "reason": "no_amd_devices", "devices": []}
    powershell = shutil.which("powershell") or shutil.which("pwsh")
    if powershell is None:
        return {"status": "unavailable", "reason": "powershell_not_found", "devices": []}
    script = (
        "Get-CimInstance Win32_VideoController | "
        "Select-Object Name,DriverVersion,AdapterRAM,PNPDeviceID | "
        "ConvertTo-Json -Compress"
    )
    try:
        result = subprocess.run(
            [powershell, "-NoProfile", "-NonInteractive", "-Command", script],
            capture_output=True,
            text=True,
            timeout=6,
            creationflags=_no_window_flags(),
        )
        if result.returncode:
            return {"status": "unavailable", "reason": "windows_gpu_query_failed", "devices": []}
        devices = parse_windows_amd_adapters(result.stdout, amd_pci_arch)
        if not devices:
            return {"status": "unavailable", "reason": "no_amd_devices", "devices": []}
        return {"status": "observed", "source": "win32_video_controller", "devices": devices}
    except subprocess.TimeoutExpired:
        return {"status": "unavailable", "reason": "probe_timeout", "devices": []}
    except (OSError, UnicodeError, ValueError, TypeError):
        return {"status": "unavailable", "reason": "windows_gpu_query_failed", "devices": []}


def windows_cpu_features() -> tuple[dict, str, dict]:
    getter = getattr(sys, "getwindowsversion", None)
    build: int | None = None
    if getter is not None:
        try:
            raw_build = getattr(getter(), "build", None)
            build = raw_build if isinstance(raw_build, int) and raw_build > 0 else None
        except OSError:
            build = None
    if build is None or build < _WINDOWS_AVX_FEATURE_MIN_BUILD:
        reason = "unsupported_windows_build" if build is not None else "windows_build_unavailable"
        return (
            {"avx2": None, "avx512": None},
            "kernel32:IsProcessorFeaturePresent",
            {"avx2": reason, "avx512": reason},
        )
    try:
        import ctypes

        kernel32 = ctypes.windll.kernel32
        avx2 = bool(kernel32.IsProcessorFeaturePresent(40))
        avx512 = bool(kernel32.IsProcessorFeaturePresent(41))
        return {"avx2": avx2, "avx512": avx512}, "kernel32:IsProcessorFeaturePresent", {}
    except (AttributeError, OSError):
        return (
            {"avx2": None, "avx512": None},
            "kernel32:IsProcessorFeaturePresent",
            {"avx2": "query_failed", "avx512": "query_failed"},
        )
