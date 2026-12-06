"""Native macOS power policy; Linux governor/EPP remain explicitly unavailable."""

import re

from inferyard.contracts.power_policy import LEGACY_SOURCE, SOURCE, valid_power_policy
from inferyard.platforms.macos_native import cf_cstr, load_cf_iokit

_CF_CACHE: dict[int, tuple[object, object]] = {}


def _policy_record(source: str, ac_online: bool, low_power_mode: int, power_mode) -> dict:
    return {
        "source": source,
        "ac_online": ac_online,
        "low_power_mode": low_power_mode,
        "power_mode": "unsupported" if power_mode is None else power_mode,
        "power_mode_supported": power_mode is not None,
    }


def parse(text, ac_online):
    if type(ac_online) is not bool or not isinstance(text, str):
        return None
    sections, active = {}, None
    for line in text.splitlines():
        if line in ("Battery Power:", "AC Power:"):
            active = line[:-1]
            if active in sections:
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
    return _policy_record(LEGACY_SOURCE, ac_online, values["lowpowermode"], values.get("powermode"))


def native_policy(ac_online, low_power_mode, power_mode):
    """Build the current IOKit policy. power_mode None means the key is absent."""
    if type(ac_online) is not bool or type(low_power_mode) is not int or low_power_mode not in (0, 1):
        return None
    if power_mode is not None and (type(power_mode) is not int or power_mode not in (0, 1, 2)):
        return None
    return _policy_record(SOURCE, ac_online, low_power_mode, power_mode)


def read_native():
    """Read AC/battery and the active power profile live via IOKit (~0.5ms)."""
    try:
        return _read_iokit()
    except AttributeError, OSError, ValueError:
        return None, None


def _cf():
    import ctypes as c

    key = id(c.CDLL)
    if (cached := _CF_CACHE.get(key)) is not None:
        return cached
    pair = load_cf_iokit(
        {
            "CFStringGetCString": ([c.c_void_p, c.c_char_p, c.c_long, c.c_uint], c.c_bool),
            "CFRelease": ([c.c_void_p], None),
            "CFGetTypeID": ([c.c_void_p], c.c_ulong),
            "CFNumberGetTypeID": ([], c.c_ulong),
            "CFDictionaryGetTypeID": ([], c.c_ulong),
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
    if len(_CF_CACHE) < 4:
        _CF_CACHE[key] = pair
    return pair


def _number(core, ref):
    import ctypes

    if not ref:
        return None
    if core.CFGetTypeID(ref) != core.CFNumberGetTypeID() or core.CFNumberIsFloatType(ref):
        raise ValueError("invalid_power_setting")
    value = ctypes.c_longlong()
    if not core.CFNumberGetValue(ref, 11, ctypes.byref(value)):
        raise ValueError("invalid_power_setting")
    return int(value.value)


def _section(core, preferences, name):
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


def _read_iokit():
    core, iokit = _cf()
    blob, preferences = iokit.IOPSCopyPowerSourcesInfo(), iokit.IOPMCopyPMPreferences()
    try:
        if not blob or not preferences:
            return None, None
        kind = cf_cstr(core, iokit.IOPSGetProvidingPowerSourceType(blob))
        ac = True if kind == "AC Power" else False if kind == "Battery Power" else None
        if ac is None:
            return None, None
        if not (section := _section(core, preferences, "AC Power" if ac else "Battery Power")):
            return ac, None
        low = _number(core, _section(core, section, "LowPowerMode"))
        mode = _number(core, _section(core, section, "powermode"))
        if mode is None:
            mode = _number(core, _section(core, section, "PowerMode"))
        return ac, native_policy(ac, low, mode)
    finally:
        for ref in (blob, preferences):
            if ref:
                core.CFRelease(ref)


def assess(snapshots, conditions):
    reasons = set()
    frozen = conditions.get("macos_power_policy")
    if not valid_power_policy(frozen):
        reasons.add("macos_power_policy_not_frozen")
    for value in snapshots:
        if not valid_power_policy(value):
            reasons.add("macos_power_policy_unavailable")
        elif value != frozen:
            reasons.add("macos_power_policy_frozen_mismatch")
    if snapshots and any(value != snapshots[0] for value in snapshots[1:]):
        reasons.add("macos_power_policy_changed")
    return {
        "complete_and_stable": bool(snapshots) and not reasons,
        "reasons": sorted(reasons),
        "snapshot_count": len(snapshots),
    }
