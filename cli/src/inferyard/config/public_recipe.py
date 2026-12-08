"""Bounded public reproduction conditions; unknown text remains locally required."""

import ipaddress
from collections.abc import Callable
from pathlib import Path

from inferyard._io import sha256_bytes
from inferyard.contracts.json_digest import SCORER_VERSION
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError

type JsonScalar = str | int | float | bool | None
type JsonNode = JsonScalar | list[JsonNode] | dict[str, JsonNode]
type JsonObject = dict[str, JsonNode]
type Number = Callable[[int | float | None], int | float | None]
BINDINGS = {"-m": "model", "--model": "model", "--chat-template-file": "template", "--host": "host", "--port": "port"}


def fingerprint(value):
    return sha256_bytes(json_bytes(value))


def portable_startup(config):
    args, normalized, seen, index = config["engine"]["startup_args"], [], set(), 0
    while index < len(args):
        argument = args[index]
        flag, separator, inline = argument.partition("=")
        binding = BINDINGS.get(flag)
        if binding is None:
            normalized.append(argument)
            index += 1
            continue
        if binding in seen:
            raise EvidenceError("duplicate_startup_binding")
        seen.add(binding)
        if separator:
            value = inline
        else:
            index += 1
            if index >= len(args):
                raise EvidenceError("missing_startup_binding")
            value = args[index]
        if not value or value.startswith("-"):
            raise EvidenceError("invalid_startup_binding")
        if binding in ("model", "template"):
            key = "local_path" if binding == "model" else "template_path"
            if Path(value).resolve() != Path(config["model"][key]).resolve():
                raise EvidenceError("startup_artifact_binding_mismatch")
        if binding == "host":
            try:
                if value != "localhost" and not ipaddress.ip_address(value).is_loopback:
                    raise ValueError
            except ValueError as exc:
                raise EvidenceError("startup_host_not_loopback") from exc
        if binding == "port" and (not value.isascii() or not value.isdigit() or not 0 < int(value) < 65536):
            raise EvidenceError("invalid_startup_port")
        normalized.extend(["binding:" + binding, "<local>"])
        index += 1
    if "model" not in seen:
        raise EvidenceError("missing_startup_model_binding")
    return {
        "normalization": "local-bindings.v1", "sha256": fingerprint(normalized),
        "replaceable_bindings": sorted(seen), "artifact_bytes_verified": False,
    }


def _workload_recipe(data: JsonObject, workload: JsonObject, trial: JsonObject, numeric: Number) -> JsonObject:
    def fields(record: JsonObject, names: tuple[str, ...]) -> JsonObject:
        return {k: numeric(record[k]) for k in names if k in record}

    cases = {c["case_id"]: (i, fingerprint(c)) for i, c in enumerate(data["bundle"]["cases"])}

    def order(case_ids: list[str]) -> list[JsonNode]:
        return [{"bundle_index": cases[c][0], "case_sha256": cases[c][1]} for c in case_ids]

    protocol = workload["protocol"]
    recipe: JsonObject = {
        **fields(workload, ("repeats", "timeout_seconds", "overhead_budget_seconds", "input_target_tokens", "input_tolerance_tokens", "output_budget_tokens")),
        "protocol_kind": protocol["kind"],
        "purpose": workload["purpose"],
        "repeat_index": numeric(trial["repeat_index"]),
        "case_order": order(trial["case_order"]),
        **fields(protocol, ("duration_seconds", "max_requests", "window_seconds", "min_completed_per_case_per_window", "drain_timeout_seconds")),
        "repeat_case_orders": [
            order(t["case_order"]) for t in data["plan"]["trials"] if t["workload_id"] == trial["workload_id"]
        ],
        "position_cases": [
            {
                **{k: v for k, v in r.items() if k not in ("case_id", "family_id")},
                "bundle_index": cases[r["case_id"]][0],
                "family_id": "family-" + fingerprint(r["family_id"])[:32],
            }
            for r in workload.get("position_cases", [])
        ],
    }
    return recipe


def _optional_experiment_sections(experiment: JsonObject, numeric: Number) -> JsonObject:
    out: JsonObject = {}
    if "performance_environment" in experiment:
        env = experiment["performance_environment"]
        out["performance_environment"] = {
            k: numeric(env[k]) for k in ("max_external_cpu_percent", "max_external_interval_seconds") if k in env
        }
    if "capacity_stop" in experiment:
        out["capacity_stop"] = experiment["capacity_stop"]
    if (thresholds := experiment.get("goodput_thresholds")) is not None:
        out["goodput_thresholds"] = {
            "quality_state": thresholds["quality_state"],
            "e2e_latency_ms_max": numeric(thresholds["e2e_latency_ms_max"]),
        }
    return out


def reproduction_recipe(data: JsonObject, numeric: Number) -> JsonObject:
    config, experiment = data["config"], data["plan"]["experiment"]
    trial = next(t for t in data["plan"]["trials"] if t["trial_id"] == data["run"]["trial_id"])
    workload = next(w for w in experiment["workloads"] if w["workload_id"] == trial["workload_id"])
    required = {
        f"{section}.{key}": fingerprint(config[section][key])
        for section, key in (
            ("generation", "stop"), ("execution", "probe_prompt"),
            ("execution", "warmup_prompt"), ("conditions", "background_load"),
        )
    }

    def choice(section: str, key: str, choices: tuple[str, ...]) -> JsonNode:
        value = config[section][key]
        if value in choices:
            return value
        required[f"{section}.{key}"] = fingerprint(value)
        return None

    def boolean(value: JsonNode) -> bool:
        if type(value) is not bool:
            raise EvidenceError("invalid_public_boolean_field")
        return value

    def numeric_fields(record: JsonObject, fields: tuple[str, ...]) -> JsonObject:
        return {k: numeric(record[k]) for k in fields if k in record}

    result: JsonObject = {
        "generation": {
            "reasoning_mode": choice("generation", "reasoning_mode", ("off", "on")),
            "seed_support": choice("generation", "seed_support", ("supported", "unsupported", "unknown")),
            "stop_sequences_empty": config["generation"]["stop"] == [],
        },
        "conditions": {
            "cache_policy": choice("conditions", "cache_policy", ("disabled", "enabled", "unknown")),
            "profile": choice("conditions", "profile", ("balanced", "performance", "power-saver")),
            "governor": choice("conditions", "governor", ("powersave", "performance", "schedutil", "ondemand", "conservative", "userspace")),
            "epp": choice("conditions", "epp", ("performance", "balance_performance", "balance_power", "power", "default")),
            "ac_online": boolean(config["conditions"]["ac_online"]),
            "model_loaded": boolean(config["conditions"]["model_loaded"]),
        },
        "execution": numeric_fields(config["execution"], ("concurrency", "repeats", "timeout_seconds", "warmup_count", "idle_wait_seconds")),
        "telemetry": numeric_fields(config["telemetry"], ("interval_ms", "baseline_seconds")),
        "plan_execution": {
            **numeric_fields(experiment["execution"], ("concurrency", "automatic_retries", "seed")),
            "order": experiment["execution"]["order"],
        },
        "budget": numeric_fields(experiment["budget"], ("max_requests", "max_wall_seconds", "min_disk_bytes", "min_available_memory_bytes")),
        "workload": _workload_recipe(data, workload, trial, numeric),
        "locally_required_sha256": required,
        "limitations": [
            "local_artifacts_required", "hashes_do_not_reveal_redacted_values",
            "device_and_environment_equivalence_not_proven",
        ],
        "startup": portable_startup(config),
        "definitions": {k: v for k, v in data["run"]["definition_versions"].items() if v in ("phase2.v1", "phase2.v2", SCORER_VERSION)},
        "safety": (
            {
                **numeric_fields(experiment["safety"], ("interval_seconds", "max_external_cpu_percent")),
                "check_environment": boolean(experiment["safety"]["check_environment"]),
            }
            if "safety" in experiment
            else None
        ),
    }
    result.update(_optional_experiment_sections(experiment, numeric))
    return result
