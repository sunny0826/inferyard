"""Frozen environment requirements; opt-outs do not suppress observations."""

from inferyard.contracts.power_policy import valid_power_policy


def requires_match(conditions, field):
    return field != "epp" or conditions.get("require_epp_match", True)


def mismatches(conditions, environment):
    allowed_unknown = (
        {"ac_online", "profile", "governor", "epp"} if environment.get("platform") == "Windows"
        else {"profile", "governor", "epp"} if environment.get("platform") == "Darwin"
        else set()
    ) if conditions.get("allow_unknown_environment", False) else set()
    result = [
        f for f in ("ac_online", "profile", "governor", "epp")
        if requires_match(conditions, f)
        and not (f in allowed_unknown and environment.get(f) is None)
        and (environment.get(f) is None or environment[f] != conditions[f])
    ]
    if "macos_power_policy" in conditions:
        obs = environment.get("macos_power_policy")
        if environment.get("platform") != "Darwin" or not valid_power_policy(obs) or obs != conditions["macos_power_policy"]:
            result.append("macos_power_policy")
    return result


def admission(conditions, environment, *, diagnostic=False, policy=None):
    """New explicit policy affects admission only; observations remain unfiltered."""
    legacy = mismatches(conditions, environment)
    source = "plan" if policy is not None else "config"
    policy = conditions.get("environment_admission") if policy is None else policy
    fields = ("ac_online", "profile", "governor", "epp", "macos_power_policy")
    diffs = [f for f in fields if f in conditions and (environment.get(f) is None or environment.get(f) != conditions[f])]
    required = policy["required_fields"] if policy is not None else legacy
    blockers = legacy if policy is None else [
        f for f in required if environment.get(f) is None or environment.get(f) != conditions.get(f)
    ]
    return {
        "definition": "environment-admission.v2",
        "diagnostic": diagnostic,
        "policy_source": source if policy is not None else "legacy",
        "policy": policy,
        "differences": diffs,
        "required_fields": list(required),
        "blockers": [] if diagnostic else blockers,
    }
