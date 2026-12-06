"""Semantic validation of experiments and evidence envelopes."""

from importlib import import_module
import math
from pathlib import PurePosixPath, PureWindowsPath

from inferyard.contracts.json_digest import check_contracts, require_contract
from inferyard.contracts.plan_math import plan_hash, workload_budget


def unique(values, path):
    require_contract(len(values) == len(set(values)), path, "duplicate identifier")


def validate_artifact_reference(ref, path):
    name = ref["path"]
    parts = tuple(p for p in name.split("/") if p and p != ".")
    require_contract(
        not (name.startswith("/") or ".." in parts or "\\" in name or ":" in name),
        path, "requires a relative contained artifact path",
    )
    require_contract(bool(parts) and not any(p.startswith(".") for p in parts), path, "invalid artifact path")


def _environment_admission(data, path):
    if "environment_admission" in data:
        unique(data["environment_admission"]["required_fields"], f"{path}.required_fields")


def _experiment(data):
    from inferyard.contracts.context_speed_profile import validate_experiment_profile

    validate_experiment_profile(data)
    _environment_admission(data, "experiment.environment_admission")
    ex, comp = data["execution"], data["comparison"]
    check_contracts((
        ((ex["order"] == "seeded") == (ex["seed"] is not None), "experiment.execution.seed", "required exactly for seeded order"),
        ((comp["mode"] == "config") == (comp["factor"] is not None), "experiment.comparison.factor", "required exactly for config mode"),
    ))
    unique([w["workload_id"] for w in data["workloads"]], "experiment.workloads")
    for i, w in enumerate(data["workloads"]):
        path = f"experiment.workloads[{i}]"
        for field in ("config", "bundle"):
            validate_artifact_reference(w[field], f"{path}.{field}.path")
        tol, target, proto = w.get("input_tolerance_tokens", 0), w["input_target_tokens"], w["protocol"]
        check_contracts((
            (not ((target is None and tol) or (target is not None and tol >= target)), f"{path}.input_tolerance_tokens", "requires target and a positive lower bound"),
            ("output_mode" not in w or (w["purpose"] == "performance" and proto["kind"] == "fixed"), f"{path}.output_mode", "requires fixed performance workload"),
        ))
        unique(proto["case_ids"], f"{path}.protocol.case_ids")
        if proto["kind"] == "duration":
            check_contracts((
                (all(proto[k] >= 1e-9 for k in ("duration_seconds", "window_seconds", "drain_timeout_seconds")), f"{path}.protocol", "duration below clock resolution"),
                (proto["duration_seconds"] / proto["window_seconds"] <= 100_000, f"{path}.protocol", "window expansion limit exceeded"),
                (w["purpose"] == "stability", f"{path}.purpose", "duration requires stability purpose"),
                (proto["window_seconds"] <= proto["duration_seconds"], f"{path}.protocol.window_seconds", "exceeds duration"),
                (proto["drain_timeout_seconds"] >= w["timeout_seconds"], f"{path}.protocol.drain_timeout_seconds", "below deadline"),
            ))
        else:
            require_contract(w["purpose"] != "stability", f"{path}.protocol.kind", "stability requires duration protocol")


def _plan(data):
    _experiment(data["experiment"])
    require_contract(
        data["experiment"].get("profile") != "context-speed.v1" or [t["repeat_index"] for t in data["trials"]] == list(range(5)),
        "plan.trials", "context speed requires frozen repeat order",
    )
    unique([t["trial_id"] for t in data["trials"]], "plan.trials")
    workloads = {w["workload_id"]: w for w in data["experiment"]["workloads"]}
    bindings = data["runtime_bindings"]
    unique([b["workload_id"] for b in bindings], "plan.runtime_bindings")
    require_contract(not bindings or {b["workload_id"] for b in bindings} == set(workloads), "plan.runtime_bindings", "bindings must cover every workload")
    for b in bindings:
        validate_artifact_reference(b["config"], "plan.runtime_bindings.config")
        origin = b["source_directory"]
        require_contract(PurePosixPath(origin).is_absolute() or PureWindowsPath(origin).is_absolute(), "plan.runtime_bindings.source_directory", "requires absolute origin")
    repeats = {k: [] for k in workloads}
    for i, t in enumerate(data["trials"]):
        path = f"plan.trials[{i}]"
        w = workloads.get(t["workload_id"])
        require_contract(w is not None, f"{path}.workload_id", "unknown workload")
        repeats[t["workload_id"]].append(t["repeat_index"])
        proto = w["protocol"]
        unique(t["case_order"], f"{path}.case_order")
        limit, expected, total = workload_budget(w)
        check_contracts((
            (set(t["case_order"]) == set(proto["case_ids"]), f"{path}.case_order", "does not match frozen case set"),
            (data["experiment"]["execution"]["order"] != "fixed" or t["case_order"] == proto["case_ids"], f"{path}.case_order", "fixed order changed"),
            (t["request_limit"] == limit, f"{path}.request_limit", "inconsistent request limit"),
            (math.isclose(t["request_budget_seconds"], expected), f"{path}.request_budget_seconds", "inconsistent budget"),
            (math.isclose(t["total_budget_seconds"], total), f"{path}.total_budget_seconds", "inconsistent total budget"),
        ))
    for k, indices in repeats.items():
        require_contract(len(indices) == workloads[k]["repeats"] and sorted(indices) == list(range(len(indices))), "plan.trials", "missing or duplicate repetition")
    limit = sum(t["request_limit"] for t in data["trials"])
    seconds = sum(t["request_budget_seconds"] for t in data["trials"])
    total_s = sum(t["total_budget_seconds"] for t in data["trials"])
    budget = data["experiment"]["budget"]
    check_contracts((
        (data["request_limit"] == limit and math.isclose(data["request_budget_seconds"], seconds), "plan", "totals do not match trials"),
        (math.isclose(data["total_budget_seconds"], total_s), "plan.total_budget_seconds", "totals do not match trials"),
        (limit <= budget["max_requests"] and data["total_budget_seconds"] <= budget["max_wall_seconds"], "plan", "exceeds frozen budget"),
        (data["plan_sha256"] == plan_hash(data), "plan.plan_sha256", "content hash mismatch"),
    ))


def _run(data):
    check_contracts((
        ((data["relation"] != "initial") == (data["parent_run_id"] is not None), "run.parent_run_id", "lineage relation requires a parent"),
        (data["parent_run_id"] != data["run_id"], "run.parent_run_id", "cannot reference self"),
        (bool(data["resumed_case_ids"]) == (data["relation"] == "resume"), "run.resumed_case_ids", "required exactly for resume"),
    ))
    unique(data["resumed_case_ids"], "run.resumed_case_ids")


def _observation(data):
    if "analysis_id" in data:
        unique(data["source_run_ids"], "metric_observation.source_run_ids")
    absent = data["status"] in ("missing", "not_applicable")
    start, end, num, den = data["sampled_start_ns"], data["sampled_end_ns"], data["numerator"], data["denominator"]
    check_contracts((
        (absent == (data["value"] is None) and absent == (data["missing_reason"] is not None), "metric_observation.status", "value and missing reason disagree"),
        (not (absent and data["comparison_eligible"]), "metric_observation.comparison_eligible", "missing values not comparable"),
        (absent or (bool(data["sample_count"]) and bool(data["evidence_refs"])), "metric_observation", "observed value requires samples and evidence"),
        ((start is None) == (end is None) and (start is None or end >= start), "metric_observation.sampled_end_ns", "invalid observation interval"),
        (data["coverage_ratio"] is None or start is not None, "metric_observation.coverage_ratio", "requires an observation interval"),
        ((num is None) == (den is None), "metric_observation.denominator", "rate requires both counts"),
        (num is None or (num <= den and not (den == 0 and data["value"] is not None)), "metric_observation.numerator", "invalid rate counts"),
        (num is None or data["value"] is None or math.isclose(data["value"], num / den), "metric_observation.value", "inconsistent rate"),
    ))
    for ref in data["evidence_refs"]:
        validate_artifact_reference(ref, "metric_observation.evidence_refs")


def validate_semantics(kind, data):
    if kind == "context_speed_result":
        from inferyard.contracts.context_speed import validate_result

        return validate_result(data)
    if kind == "studio_report":
        from inferyard.contracts.schemas_studio_report import validate_studio_report

        return validate_studio_report(data)
    if kind in ("inputs", "observation_record", "prepared_request", "manifest", "summary"):
        from inferyard.contracts.contracts_storage import validate_storage

        return validate_storage(kind, data)
    if kind in ("config", "config_input"):
        from inferyard.contracts.engine_profiles import is_local

        mod = "inferyard.contracts.local_engines" if is_local(data) else "inferyard.contracts.lab"
        import_module(mod).validate_config(data)
        _environment_admission(data["conditions"], "config.conditions.environment_admission")
        if kind == "config" and "macos_power_policy" in data["conditions"]:
            from inferyard.contracts.power_policy import valid_power_policy

            require_contract(valid_power_policy(data["conditions"]["macos_power_policy"]), "config.conditions.macos_power_policy", "inconsistent native policy")
        return
    if kind == "sample":
        from inferyard.contracts.validation import _sample_invariants

        _sample_invariants(data)
        coll = data.get("collector")
        sample_hooks = {
            "linux-resource.v2": ("inferyard.contracts.schemas_resources", "validate_resource_sample"),
            "macos-resource.v1": ("inferyard.contracts.schemas_resources", "validate_resource_sample"),
            "linux-sensors.v2": ("inferyard.contracts.schemas_sensors", "validate_sensor_sample"),
            "macos-smc.v1": ("inferyard.contracts.schemas_sensors", "validate_sensor_sample"),
            "nvidia-gpu-memory.v1": ("inferyard.contracts.schemas_gpu_memory", "validate_gpu_memory_sample"),
        }
        if coll in sample_hooks:
            mod, fn = sample_hooks[coll]
            getattr(import_module(mod), fn)(data)
        return
    if kind == "event":
        from inferyard.contracts.validation import _event_invariants

        if data["event_type"] in ("duration_started", "duration_closed"):
            require_contract(data["request_id"] is None and data["phase"] == "formal", "event.duration", "window event must not bind a request")
            return
        _event_invariants(data)
        if data["event_type"] == "score":
            validate_semantics("score", data["data"])
        elif data["event_type"] == "engine_timings":
            from inferyard.contracts.engine_timing import capture_timings

            raw = data["data"]
            expected = {**capture_timings(raw, final=raw["final"], definition=raw["definition"]), "speculative": raw["speculative"]}
            require_contract(raw == expected, "event.engine_timings", "inconsistent numeric timing evidence")
        return
    if kind == "selection":
        return unique(data["case_ids"], "selection.case_ids")
    if kind == "bundle":
        from inferyard.contracts.bundle import validate_bundle_semantics

        return validate_bundle_semantics(data)
    if kind == "score":
        check_contracts((
            (data["quality_state"] != "unscorable" or bool(data["reason"]), "score.reason", "unscorable output requires reason"),
            ((data["category"] in ("performance", "svg")) == (data["quality_state"] == "not_applicable"), "score.quality_state", "unscored category must be not applicable"),
        ))
        return
    if kind in ("closed_concurrency", "native_tools", "total_observer_control"):
        return import_module(f"inferyard.extensions.{kind}").validate_spec(data)
    if kind in ("experiment", "plan", "run", "metric_observation"):
        return {"experiment": _experiment, "plan": _plan, "run": _run, "metric_observation": _observation}[kind](data)
    if kind == "metric_definition":
        for ref in data["evidence_refs"]:
            validate_artifact_reference(ref, "metric_definition.evidence_refs")
        require_contract(data["implementation_status"] != "verified" or bool(data["evidence_refs"]), "metric_definition.evidence_refs", "verification requires evidence")
        unique(data["required_capabilities"], "metric_definition.required_capabilities")
    elif kind == "analysis":
        unique([r["run_id"] for r in data["source_runs"]], "analysis.source_runs")
        require_contract(data["analysis_id"] != data["parent_analysis_id"], "analysis.parent_analysis_id", "cannot reference self")
        sources = {r["run_id"] for r in data["source_runs"]}
        for m in data["metrics"]:
            _observation(m)
            if "analysis_id" in m:
                require_contract(m["analysis_id"] == data["analysis_id"] and set(m["source_run_ids"]).issubset(sources), "analysis.metrics.analysis_id", "aggregate source binding mismatch")
            else:
                require_contract(m["run_id"] in sources, "analysis.metrics.run_id", "unknown source run")
