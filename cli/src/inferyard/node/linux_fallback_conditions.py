"""Linux 远端节点后备候选配置的环境准入字段同步。

macOS 的 `build_community_config` 面向本机桌面环境，留下 `governor` / `epp` 为
`"unknown"` 并依赖 `allow_unknown_environment` 豁免；Linux 上该豁免不生效，因此
Trial 1 会因 `frozen_environment_mismatch` 直接失败。本模块把可观测到的环境字段
同步进 `config["conditions"]`，并在云端 Linux VM 缺少电源/调频传感器时显式声明
`environment_admission` 策略。

术语遵循 report/glossary.md：环境准入（environment admission）、候选配置
（candidate config）、观测值（observed value）。
"""

from __future__ import annotations

# 云端 Linux VM 缺少 ACPI 电源与 cpufreq 节点时使用的显式准入策略：不要求任何字段，
# 差异仍由 differences 完整记录。
UNOBSERVABLE_ADMISSION = {"definition": "environment-admission.v2", "required_fields": []}

# 写入候选配置的条件字段；顺序固定以便测试与渲染稳定。
_OBSERVED_STRING_FIELDS = ("profile", "governor")


def _observed_string(env_snap: dict, field: str) -> str | None:
    value = env_snap.get(field)
    if isinstance(value, str) and value.strip():
        return value
    return None


def _observed_bool(env_snap: dict, field: str) -> bool | None:
    value = env_snap.get(field)
    return value if type(value) is bool else None


def linux_conditions_admitted(env_snap: dict) -> bool:
    """Return whether every power/frequency sensor this module needs was observable."""
    return (
        _observed_bool(env_snap, "ac_online") is not None
        and _observed_string(env_snap, "profile") is not None
        and _observed_string(env_snap, "governor") is not None
    )


def apply_linux_fallback_conditions(config: dict, env_snap: dict) -> None:
    """Align a Linux fallback candidate's conditions with the observed host environment.

    When power and frequency sensors are fully observable the conditions carry the real
    values and stay under strict admission. When any of `ac_online` / `profile` /
    `governor` is missing (cloud Linux VMs without ACPI or cpufreq nodes) the available
    values are still recorded, and an explicit `environment_admission` policy with no
    required fields keeps the candidate admissible instead of rejecting it on sensors
    the VM does not expose.
    """
    conditions = config["conditions"]
    admitted = linux_conditions_admitted(env_snap)

    if admitted:
        conditions["ac_online"] = _observed_bool(env_snap, "ac_online")
        for field in _OBSERVED_STRING_FIELDS:
            conditions[field] = _observed_string(env_snap, field)
    else:
        # 缺少可观测值时保留 macOS 模板的可用默认值，避免把 None 写进 schema。
        conditions["ac_online"] = _observed_bool(env_snap, "ac_online")
        if conditions["ac_online"] is None:
            conditions["ac_online"] = True
        for field in _OBSERVED_STRING_FIELDS:
            observed = _observed_string(env_snap, field)
            if observed is not None:
                conditions[field] = observed
        conditions["environment_admission"] = dict(UNOBSERVABLE_ADMISSION)

    epp = _observed_string(env_snap, "epp")
    if epp is not None:
        conditions["epp"] = epp
        conditions["require_epp_match"] = True
    else:
        conditions["epp"] = "unknown"
        conditions["require_epp_match"] = False
