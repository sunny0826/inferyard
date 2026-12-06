"""Native macOS process identity and IOKit power policy; never manage the service lifecycle."""

import os
import platform
import re
from pathlib import Path

from inferyard.contracts.json_digest import LEGACY_SOURCE, SOURCE as POWER_SOURCE, valid_power_policy
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.identity import stat_file
from inferyard.platforms.macos_native import (
    boot_id, cached_sysctl_string, cf_cstr, load_cf_iokit, microseconds, psutil_module,
    swap_snapshot,
)
from inferyard.platforms.macos_process import mapped_file, matching_listener, tcp_listener_records
from inferyard.platforms.platform_io import durability
from inferyard.platforms.startup_arguments import argument_values, verify_process_pipeline

_CF_POWER_CACHE: dict[int, tuple[object, object]] = {}


def _power_record(source: str, ac_online: bool, low_power_mode: int, power_mode) -> dict:
    return {
        "source": source, "ac_online": ac_online, "low_power_mode": low_power_mode,
        "power_mode": "unsupported" if power_mode is None else power_mode,
        "power_mode_supported": power_mode is not None,
    }


def parse_power_policy(text, ac_online):
    if type(ac_online) is not bool or not isinstance(text, str):
        return None
    sections, active = {}, None
    for line in text.splitlines():
        if line in ("Battery Power:", "AC Power:"):
            if (active := line[:-1]) in sections:
                return None
            sections[active] = {}
        elif active:
            if match := re.fullmatch(r"\s+(lowpowermode|powermode)\s+([0-2])\s*", line):
                key, value = match.groups()
                if key in sections[active]:
                    return None
                sections[active][key] = int(value)
            elif re.match(r"\s+(lowpowermode|powermode)\b", line):
                return None
    values = sections.get("AC Power" if ac_online else "Battery Power", {})
    if values.get("lowpowermode") not in (0, 1):
        return None
    return _power_record(LEGACY_SOURCE, ac_online, values["lowpowermode"], values.get("powermode"))


def native_power_policy(ac_online, low_power_mode, power_mode):
    if type(ac_online) is not bool or type(low_power_mode) is not int or low_power_mode not in (0, 1):
        return None
    if power_mode is not None and (type(power_mode) is not int or power_mode not in (0, 1, 2)):
        return None
    return _power_record(POWER_SOURCE, ac_online, low_power_mode, power_mode)


def _power_cf():
    import ctypes as c

    key = id(c.CDLL)
    if (cached := _CF_POWER_CACHE.get(key)) is not None:
        return cached
    pair = load_cf_iokit(
        {
            "CFStringGetCString": ([c.c_void_p, c.c_char_p, c.c_long, c.c_uint], c.c_bool),
            "CFRelease": ([c.c_void_p], None), "CFGetTypeID": ([c.c_void_p], c.c_ulong),
            "CFNumberGetTypeID": ([], c.c_ulong), "CFDictionaryGetTypeID": ([], c.c_ulong),
            "CFNumberIsFloatType": ([c.c_void_p], c.c_bool),
            "CFDictionaryGetValue": ([c.c_void_p, c.c_void_p], c.c_void_p),
            "CFStringCreateWithCString": ([c.c_void_p, c.c_char_p, c.c_uint], c.c_void_p),
            "CFNumberGetValue": ([c.c_void_p, c.c_int, c.c_void_p], c.c_bool),
        },
        {
            "IOPSCopyPowerSourcesInfo": ([], c.c_void_p),
            "IOPSGetProvidingPowerSourceType": ([c.c_void_p], c.c_void_p),
            "IOPMCopyPMPreferences": ([], c.c_void_p),
        },
    )
    if len(_CF_POWER_CACHE) < 4:
        _CF_POWER_CACHE[key] = pair
    return pair


def _cf_number(core, ref):
    import ctypes

    if not ref:
        return None
    if core.CFGetTypeID(ref) != core.CFNumberGetTypeID() or core.CFNumberIsFloatType(ref):
        raise ValueError("invalid_power_setting")
    value = ctypes.c_longlong()
    if not core.CFNumberGetValue(ref, 11, ctypes.byref(value)):
        raise ValueError("invalid_power_setting")
    return int(value.value)


def _cf_section(core, preferences, name):
    if not preferences or core.CFGetTypeID(preferences) != core.CFDictionaryGetTypeID():
        raise ValueError("invalid_power_preferences")
    key = core.CFStringCreateWithCString(None, name.encode(), 0x08000100)
    try:
        if not key:
            raise ValueError("power_setting_key_unavailable")
        return core.CFDictionaryGetValue(preferences, key)
    finally:
        if key:
            core.CFRelease(key)


def read_native_power():
    """Read AC/battery and the active power profile live via IOKit (~0.5ms)."""
    try:
        core, iokit = _power_cf()
        blob, preferences = iokit.IOPSCopyPowerSourcesInfo(), iokit.IOPMCopyPMPreferences()
        try:
            if not blob or not preferences:
                return None, None
            kind = cf_cstr(core, iokit.IOPSGetProvidingPowerSourceType(blob))
            ac = True if kind == "AC Power" else False if kind == "Battery Power" else None
            if ac is None:
                return None, None
            if not (section := _cf_section(core, preferences, "AC Power" if ac else "Battery Power")):
                return ac, None
            low = _cf_number(core, _cf_section(core, section, "LowPowerMode"))
            mode = _cf_number(core, _cf_section(core, section, "powermode"))
            if mode is None:
                mode = _cf_number(core, _cf_section(core, section, "PowerMode"))
            return ac, native_power_policy(ac, low, mode)
        finally:
            for ref in (blob, preferences):
                if ref:
                    core.CFRelease(ref)
    except AttributeError, OSError, ValueError:
        return None, None


def assess_power_policy(snapshots, conditions):
    reasons, frozen = set(), conditions.get("macos_power_policy")
    if not valid_power_policy(frozen):
        reasons.add("macos_power_policy_not_frozen")
    for value in snapshots:
        if not valid_power_policy(value):
            reasons.add("macos_power_policy_unavailable")
        elif value != frozen:
            reasons.add("macos_power_policy_frozen_mismatch")
    if snapshots and any(value != snapshots[0] for value in snapshots[1:]):
        reasons.add("macos_power_policy_changed")
    return {"complete_and_stable": bool(snapshots) and not reasons, "reasons": sorted(reasons), "snapshot_count": len(snapshots)}


def process_start_ticks(pid):
    psutil = psutil_module()
    try:
        if type(pid) is not int or pid <= 0:
            raise PreflightError("service_process_unavailable")
        return microseconds(psutil.Process(pid)._proc.create_time(monotonic=True))
    except psutil.NoSuchProcess as exc:
        raise PreflightError("service_process_unavailable") from exc
    except (AttributeError, OSError, ValueError, psutil.Error) as exc:
        raise PreflightError("service_identity_unreadable") from exc


def process_arguments(pid):
    psutil = psutil_module()
    try:
        before = process_start_ticks(pid)
        arguments = psutil.Process(pid).cmdline()
        if not arguments or not all(isinstance(value, str) for value in arguments):
            raise PreflightError("service_identity_unreadable")
        if process_start_ticks(pid) != before:
            raise PreflightError("service_process_identity_changed")
        return arguments
    except (OSError, psutil.Error) as exc:
        raise PreflightError("service_identity_unreadable") from exc


def memory_available():
    psutil = psutil_module()
    try:
        value = psutil.virtual_memory().available
        if type(value) is not int or value < 0:
            raise ValueError
        return value
    except (OSError, ValueError, psutil.Error) as exc:
        raise PreflightError("system_memory_unavailable") from exc


def _listener_identity(pid, address, port, rows):
    matches = [row for row in rows if matching_listener(row, address, port)]
    if len(matches) != 1 or matches[0]["p"] != pid:
        raise PreflightError("endpoint_pid_mismatch")
    return f"macos:tcp:{address}:{port}:pid:{pid}"


def verify_listener(pid, address, port):
    before = process_start_ticks(pid)
    rows = tcp_listener_records(pid)
    if process_start_ticks(pid) != before:
        raise PreflightError("service_process_identity_changed")
    return _listener_identity(pid, address, port, rows)


def _bound_metal_library(bound_files, library):
    for item in bound_files:
        try:
            if os.path.samefile(item.path, library):
                return item
        except OSError:
            continue
    return None


def _metal_binding(config, engine, pid, rows, bound_files=None):
    values = [v for _, _, v in argument_values(config["engine"]["startup_args"], ("-ngl", "--gpu-layers", "--n-gpu-layers")) if v is not None]
    if len(values) != 1 or not values[0].isdecimal() or int(values[0]) <= 0:
        raise PreflightError("metal_offload_configuration_unverified")
    library = Path(engine.path).parent / "libggml-metal.dylib"
    identity = _bound_metal_library(bound_files or (), library)
    if identity is None and (manifest_path := config["engine"].get("runtime_library_manifest")):
        try:
            manifest = strict_json_loads(Path(manifest_path).read_text())
            if isinstance(manifest, dict) and library.name in manifest and library.is_file():
                identity = stat_file(library)
        except (OSError, KeyError, ContractError):
            identity = None
    loaded = identity is not None and mapped_file(pid, identity, rows)
    if loaded and not identity.unchanged():
        raise PreflightError("identity_file_changed")
    return {
        "backend": "metal", "loaded_library": identity.path if loaded else None,
        "library_sha256": (identity.sha256 or None) if loaded else None,
        "source": "lsof:txt:file_identity" if loaded else "startup_offload_flags",
        "startup_offload_configuration_verified": True, "gpu_residency": "not_observed",
    }


def metal_capability():
    from inferyard.platforms.device_macos import apple_gpu_snapshot, arm64_capable

    if arm64_capable() is not True:
        raise PreflightError("metal_device_unavailable")
    gpu = apple_gpu_snapshot(unified_memory=True)
    if gpu["status"] != "observed" or not any(
        row.get("metal_supported") is True and row.get("name", "").startswith("Apple") for row in gpu["devices"]
    ):
        raise PreflightError("metal_device_unavailable")
    return {"apple_silicon": True, "apple_gpu": gpu, "gpu": {"backend": "metal", **gpu}}


def verify_process(config, model, engine, address, port, *, bound_files=None):
    psutil = psutil_module()

    def _read_rows(_proc, pid, expected):
        rows = tcp_listener_records(pid)
        if process_start_ticks(pid) != expected:
            raise PreflightError("service_process_identity_changed")
        return rows

    def _post_listener(_proc, pid, debug):
        metal = _metal_binding(config, engine, pid, None, bound_files) if config["engine"].get("backend") == "metal" else None
        return {**({"slots_debug_environment_verified": True} if debug else {}), **({"gpu_backend": metal} if metal else {})}

    def _after_recheck(_proc, _pid):
        if not engine.unchanged() or not model.unchanged():
            raise PreflightError("identity_file_changed")
        return {}

    return verify_process_pipeline(
        config, model, engine,
        get_start_ticks=process_start_ticks, open_process=psutil.Process,
        match_exe=lambda proc, eng: ((st := Path(proc.exe()).stat()).st_dev, st.st_ino) == (eng.device, eng.inode),
        pre_args=_read_rows, read_args=lambda _proc, pid: process_arguments(pid)[1:],
        has_slots_debug=lambda proc: proc.environ().get("LLAMA_SERVER_SLOTS_DEBUG") == "1",
        read_cwd=lambda proc: Path(proc.cwd()),
        check_listener=lambda _proc, pid, rows: {
            "process_start_source": "psutil:macos:raw_kernel_starttime:microseconds",
            "listener_inode": None, "listener_identity": _listener_identity(pid, address, port, rows),
            "listener_source": "lsof:TCP:LISTEN:pid",
        },
        post_listener=_post_listener, after_recheck=_after_recheck,
        model_binding="verified_startup_file_inode", error_types=(OSError, psutil.Error),
    )


def environment_snapshot(constants=None):
    from inferyard.platforms.environment_constants import base_environment_snapshot, constant_value

    psutil = psutil_module()
    total = available = None
    try:
        memory = psutil.virtual_memory()
        total, available = memory.total, memory.available
    except OSError, psutil.Error:
        pass
    ac, power_policy = read_native_power()
    swap = swap_snapshot()
    return base_environment_snapshot(
        constants, platform_value="Darwin",
        os_release=constant_value(constants, "os_release", lambda: {"ID": "macOS", "VERSION_ID": platform.mac_ver()[0]}),
        cpu_model=constant_value(constants, "cpu_model", lambda: cached_sysctl_string("machdep.cpu.brand_string")),
        memory_total_bytes=total, mem_available_bytes=available,
        boot_id=constant_value(constants, "boot_id", boot_id),
        memory_source="psutil:virtual_memory:available",
        ac_sources={"iokit:providing-power": "1" if ac else "0"} if ac is not None else {},
        ac_online=ac, profile=f"macos-low-power:{power_policy['low_power_mode']}" if power_policy else None,
        macos_power_policy=power_policy, swap_pages={key: swap[key] for key in ("pswpin", "pswpout")},
        swap_source=swap["source"], page_size_bytes=swap["page_size_bytes"],
        evidence_durability=constant_value(constants, "evidence_durability", durability),
        limitations=["linux_cpufreq_not_applicable", "power_policy_is_sampled_not_atomic"],
    )
