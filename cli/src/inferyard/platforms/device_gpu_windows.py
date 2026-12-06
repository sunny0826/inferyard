"""Windows Registry display-class GPU probe and CPU AVX feature check."""

from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
import sys

_DISPLAY_CLASS_KEY = r"SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}"
_WINDOWS_AVX_FEATURE_MIN_BUILD = 19041
_CIM_SCRIPT = (
    "Get-CimInstance Win32_VideoController | "
    "Select-Object Name,DriverVersion,AdapterRAM,PNPDeviceID | "
    "ConvertTo-Json -Compress"
)


def _unavail(reason: str) -> dict:
    return {"status": "unavailable", "reason": reason, "devices": []}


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
            **{
                k: "not_reported"
                for k, v in (("driver_version", driver), ("pci_device_id", pci_id), ("arch_family", arch_family))
                if v is None
            },
        }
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
        return " ".join(v for v in value if isinstance(v, str)).strip()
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
            for idx in range(256):
                try:
                    sub_name = winreg_mod.EnumKey(root, idx)
                except OSError:
                    break
                if len(sub_name) != 4 or not sub_name.isdigit():
                    continue
                try:
                    with winreg_mod.OpenKey(root, sub_name) as sub:
                        desc = _query_reg_str(winreg_mod, sub, "DriverDesc")
                        pnp = _query_reg_str(winreg_mod, sub, "MatchingDeviceId") or _query_reg_str(
                            winreg_mod, sub, "ComponentId"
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
    amd_pci_arch: dict[str, str], *, winreg_mod=None, allow_powershell: bool = True
) -> dict:
    if (reg_rows := read_winreg_display_adapters(winreg_mod)) is not None:
        devices = build_windows_amd_devices(reg_rows, amd_pci_arch)
        return {"status": "observed", "source": "winreg_display_class", "devices": devices} if devices else _unavail("no_amd_devices")
    if not allow_powershell:
        return _unavail("no_amd_devices")
    if (powershell := shutil.which("powershell") or shutil.which("pwsh")) is None:
        return _unavail("powershell_not_found")
    try:
        result = subprocess.run(
            [powershell, "-NoProfile", "-NonInteractive", "-Command", _CIM_SCRIPT],
            capture_output=True, text=True, timeout=6,
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0) if os.name == "nt" else 0,
        )
        if result.returncode:
            return _unavail("windows_gpu_query_failed")
        devices = parse_windows_amd_adapters(result.stdout, amd_pci_arch)
        return {"status": "observed", "source": "win32_video_controller", "devices": devices} if devices else _unavail("no_amd_devices")
    except subprocess.TimeoutExpired:
        return _unavail("probe_timeout")
    except (OSError, UnicodeError, ValueError, TypeError):
        return _unavail("windows_gpu_query_failed")


def windows_cpu_features() -> tuple[dict, str, dict]:
    source = "kernel32:IsProcessorFeaturePresent"
    build: int | None = None
    if (getter := getattr(sys, "getwindowsversion", None)) is not None:
        try:
            raw_build = getattr(getter(), "build", None)
            build = raw_build if isinstance(raw_build, int) and raw_build > 0 else None
        except OSError:
            build = None
    if build is None or build < _WINDOWS_AVX_FEATURE_MIN_BUILD:
        reason = "unsupported_windows_build" if build is not None else "windows_build_unavailable"
        return {"avx2": None, "avx512": None}, source, {"avx2": reason, "avx512": reason}
    try:
        import ctypes

        k32 = ctypes.windll.kernel32
        return {"avx2": bool(k32.IsProcessorFeaturePresent(40)), "avx512": bool(k32.IsProcessorFeaturePresent(41))}, source, {}
    except (AttributeError, OSError):
        return {"avx2": None, "avx512": None}, source, {"avx2": "query_failed", "avx512": "query_failed"}
