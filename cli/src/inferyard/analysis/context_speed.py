"""Project verified context-speed trials using existing timing and token definitions."""

from collections import Counter
from statistics import median

from inferyard.analysis.input_lengths import bind_token_counts
from inferyard.analysis.ledger import read_trial
from inferyard.contracts.context_speed import (
    aggregate_reasons,
    sample_reasons,
    validate_result_bindings,
)
from inferyard.contracts.context_speed_profile import PROFILE
from inferyard.contracts.engine_timing import DEFINITION, engine_rates
from inferyard.contracts.json_digest import digest
from inferyard.contracts.engine_profiles import matches_template
from inferyard.errors import EvidenceError
from inferyard.evidence.reference import file_reference
from inferyard.evidence.trial_evidence import verify_reference

_GEN_KEYS = (
    "seed",
    "temperature",
    "top_k",
    "top_p",
    "min_p",
    "presence_penalty",
    "repeat_penalty",
    "max_tokens",
)
_HW_KEYS = ("platform", "architecture", "kernel", "cpu_model", "logical_cpus", "memory_total_bytes")


def value(number=None, reason="unknown", refs=()):
    return {"value": number, "missing_reason": reason if number is None else None, "evidence_refs": list(refs)}


def _known(val):
    return val is not None and val not in ("", "unknown", "not_observed", "unavailable")


def _cohort(config, environment, token):
    hardware = {k: environment.get(k) for k in _HW_KEYS}
    if not all(_known(v) for v in hardware.values()):
        return None
    gpu, backend = environment.get("gpu", {}), config["engine"]["backend"]
    if backend == "cpu":
        hardware["gpu"] = {"backend": "not_used"}
    elif gpu.get("backend") != backend or not gpu.get("devices"):
        return None
    else:
        keys = ("index", "name", "driver_version", "memory_total_bytes") if backend == "cuda" else ("name", "metal_supported")
        devices = [{k: d.get(k) for k in keys} for d in gpu["devices"]]
        if not all(_known(v) for d in devices for v in d.values()):
            return None
        hardware["gpu"] = {"backend": backend, "devices": devices}
    return digest(
        {
            "definition": DEFINITION,
            "hardware": hardware,
            "device": config["device"],
            "model": {k: config["model"][k] for k in ("local_path", "template_sha256")},
            "engine": {k: config["engine"][k] for k in ("adapter", "release", "binary_sha256", "backend", "startup_args")},
            "conditions": config["conditions"],
            "generation": config["generation"],
            "input": token,
            "output_mode": "strict_fixed_length",
        }
    )


def _verified_trial(data):
    metadata = {}
    verified = read_trial(data["path"], metadata=metadata)
    if any(verified[k] != data[k] for k in ("run", "plan", "config", "bundle", "selection", "events_sha256", "requests")):
        raise EvidenceError("context_speed_source_changed_during_read")
    return metadata["evidence"]


def _sample(root, trial, data):
    reads = _verified_trial(data)
    prefix = data["path"].relative_to(root).as_posix()
    config, row = data["config"], data["requests"][0]
    events, _ = reads.checked_jsonl("events.jsonl")

    def ref(reference):
        if reference is None:
            return None
        verify_reference(data["path"], reference, reads=reads)
        return {**reference, "path": f"{prefix}/{reference['path']}"}

    def obs_ref(kind, stage=None):
        return ref(reads.observation_reference(kind, stage=stage))

    log = ref(reads.log_reference("events.jsonl"))
    identity = reads.observation("identity") or {}
    properties = reads.observation("service_properties") or {}
    identity_refs = [r for r in (obs_ref("identity"), obs_ref("service_properties")) if r]
    reasons = []
    if not row["engine_build_verified"]:
        reasons.append("engine_build_unverified")
    if data["run"]["diagnostic"]:
        reasons.append("diagnostic_not_formal_measurement")
    if (
        type(row.get("completion_tokens")) is not int or row["completion_tokens"] != 256
        or row.get("raw_finish_reason") != "length"
        or row.get("token_source") != "endpoint.usage"
        or row.get("token_scope") != "completion_tokens"
    ):
        reasons.append("fixed_output_unverified")
    files = {f.get("path"): f.get("sha256") for f in identity.get("files", [])}
    identity_verified = identity.get("verification") == "verified" and all(
        files.get(config[sec][pk]) == config[sec][dk]
        for sec, pk, dk in (("model", "template_path", "template_sha256"), ("engine", "binary_path", "binary_sha256"))
    )
    if not identity_verified:
        reasons.append("identity_unverified")
    context = config["conditions"]["context_size"]
    context_verified = (
        row["engine_build_verified"]
        and properties.get("total_slots") == 1
        and properties.get("default_generation_settings", {}).get("n_ctx") == context
        and properties.get("model_path") == config["model"]["local_path"]
        and matches_template(config["model"], properties, identity.get("template_identity"))
    )
    fixed_refs = []
    for stage in ("ordinary", "stream"):
        if not reads.has_observation("effective_parameters", stage=stage):
            continue
        effective = reads.observation("effective_parameters", stage=stage) or {}
        if item := obs_ref("effective_parameters", stage):
            fixed_refs.append(item)
        params = effective.get("parameters", {})
        for key in _GEN_KEYS:
            rec = params.get(key, {})
            if (
                rec.get("verification") != "verified"
                or type(rec.get("effective")) not in (int, float)
                or rec["effective"] != config["generation"][key]
                or rec.get("requested") != config["generation"][key]
            ):
                reasons.append("seed_support_unverified" if key == "seed" else "generation_parameters_unverified")
    req_events = [e for e in events if e["request_id"] == row["request_id"] and e["phase"] == "formal"]
    starts = [e for e in req_events if e["event_type"] == "request_started"]
    if len(starts) != 1 or starts[0]["data"]["case_id"] != trial["case_order"][0]:
        raise EvidenceError("context_speed_request_scope_mismatch")
    request_ref = ref(reads.request_reference(starts[0]))
    if request_ref.get("member", {}).get("request_id") != row["request_id"]:
        raise EvidenceError("context_speed_request_member_required")
    if not fixed_refs:
        fixed_refs = [r for r in (request_ref, log) if r]
    final = [e for e in req_events if e["event_type"] == "engine_timings" and e["data"]["final"]]
    if len(final) > 1:
        raise EvidenceError("context_speed_ambiguous_final_timing")
    timing = None
    if final:
        ev = final[0]
        if events[ev["seq"] - 1] != ev or any(ev[k] != data["run"][k] for k in ("run_id", "trial_id", "experiment_id")):
            raise EvidenceError("context_speed_timing_binding_mismatch")
        timing = {"file": log, "event_seq": ev["seq"], "record": ev["data"]}
    token_ref = obs_ref("token_budgets")
    counts = bind_token_counts([row["case_id"]], reads.observation("token_budgets"), 256) if row["engine_build_verified"] else {}
    token = counts.get(row["case_id"], {})
    actual = token.get("actual_input_tokens")
    usage = [e["data"] for e in req_events if e["event_type"] == "usage"]
    if (
        len(usage) != 1 or usage[0].get("source") != "endpoint.usage"
        or type(usage[0].get("prompt_tokens")) is not int or usage[0]["prompt_tokens"] != actual
    ):
        reasons.append("input_token_mismatch")
    rates = engine_rates(row)
    rec = timing["record"] if timing else None
    time_s = (
        rec["prompt_ms"] / 1000
        if rec and row["engine_build_verified"] and row["execution_state"] == "completed"
        and not rec["missing_reason"] and not rec["speculative"] and rec["prompt_ms"] > 0
        else None
    )
    columns = {
        "context": value(context if context_verified else None, "context_unverified", identity_refs if context_verified else []),
        "prompt_length": value(actual, "actual_input_unknown", [token_ref] if actual is not None else []),
        "time": value(time_s, "final_timing_unqualified", [log] if time_s is not None else []),
        **{
            name: value(rates[code]["value"], rates[code]["reason"], [log] if rates[code]["value"] is not None else [])
            for name, code in (("prefill", "L06"), ("decode", "L07"))
        },
    }
    cohort_id = _cohort(config, identity.get("environment", {}), token) if identity_verified and context_verified and token and not reasons else None
    return {
        "trial_id": trial["trial_id"],
        "repeat_index": trial["repeat_index"],
        "case_id": row["case_id"],
        "run": {
            "path": prefix,
            "run_id": data["run"]["run_id"],
            "inputs": ref(reads.input_reference("run")),
            "manifest_sha256": reads.hashes.get("manifest.json"),
            "integrity": "sealed" if reads.manifest else "unsealed",
        },
        "request_id": row["request_id"],
        "execution_state": row["execution_state"],
        "error_category": row.get("error_category"),
        "stop_reason": value(data["summary"]["stop_reason"], refs=[log]),
        "columns": columns,
        "proof": {
            "identity": identity_refs,
            "token_budget": token_ref,
            "request": request_ref,
            "final_timing": timing,
            "fixed_output": fixed_refs,
        },
        "measurement": {"valid": False, "reasons": reasons, "cohort_sha256": cohort_id},
    }


def project(root, plan, loaded, runs):
    workload = plan["experiment"]["workloads"][0]
    config = loaded[workload["workload_id"]].config.to_dict()
    bundle = loaded[workload["workload_id"]].bundle.to_dict()
    context = config["conditions"]["context_size"]
    by_trial = {d["run"]["trial_id"]: d for d in runs}
    samples = []
    for trial in plan["trials"]:
        data = by_trial.get(trial["trial_id"])
        item = (
            _sample(root, trial, data)
            if data is not None
            else {
                "trial_id": trial["trial_id"],
                "repeat_index": trial["repeat_index"],
                "case_id": trial["case_order"][0],
                "run": None,
                "request_id": None,
                "execution_state": "not_executed",
                "error_category": None,
                "stop_reason": value(),
                "columns": {k: value(reason="not_executed") for k in ("context", "prompt_length", "time", "prefill", "decode")},
                "proof": {"identity": [], "token_budget": None, "request": None, "final_timing": None, "fixed_output": []},
                "measurement": {"valid": False, "reasons": [], "cohort_sha256": None},
            }
        )
        reasons = list(dict.fromkeys([*item["measurement"]["reasons"], *sample_reasons(item, context)]))
        item["measurement"].update(valid=not reasons, reasons=reasons)
        samples.append(item)
    reasons = aggregate_reasons(samples)
    counts = Counter(s["execution_state"] for s in samples)
    summary = None
    if not reasons:
        summary = {
            "trial_ids": [s["trial_id"] for s in samples],
            "columns": {
                **{
                    k: value(samples[0]["columns"][k]["value"], refs=[r for s in samples for r in s["columns"][k]["evidence_refs"]])
                    for k in ("context", "prompt_length")
                },
                **{
                    k: {"median": median(nums := [s["columns"][k]["value"] for s in samples]), "min": min(nums), "max": max(nums)}
                    for k in ("time", "prefill", "decode")
                },
            },
        }
    result = {
        "schema_version": 3,
        "kind": "context_speed_result.v1",
        "read_state": "readable",
        "profile": PROFILE,
        "source": {
            "batch_metadata": file_reference(root, "batch.json"),
            "plan": file_reference(root, "frozen-plan/plan.json"),
            "config": file_reference(root, "frozen-plan/" + plan["runtime_bindings"][0]["config"]["path"]),
            "bundle": file_reference(root, "frozen-plan/" + workload["bundle"]["path"]),
            "plan_sha256": plan["plan_sha256"],
            "experiment_id": plan["experiment"]["experiment_id"],
            "workload_id": workload["workload_id"],
        },
        "metadata": {
            "model": {k: config["model"][k] for k in ("display_name", "template_sha256")},
            "engine": {k: config["engine"][k] for k in ("adapter", "release", "binary_sha256")},
            "bundle": {k: bundle[k] for k in ("bundle_id", "version")},
            "selected_context_tokens": context,
        },
        "execution": {
            "counts": {"planned": 5, **{k: counts[k] for k in ("completed", "failed", "cancelled", "invalid", "not_executed")}},
            "stop_reason": next((s["stop_reason"] for s in reversed(samples) if s["run"] is not None), value()),
        },
        "measurement": {
            "status": "incomplete" if reasons else "complete",
            "valid_count": sum(s["measurement"]["valid"] for s in samples),
            "reasons": reasons,
        },
        "samples": samples,
        "summary": summary,
    }
    validate_result_bindings(result, plan, {d["run"]["run_id"]: d["run"] for d in runs})
    return result
