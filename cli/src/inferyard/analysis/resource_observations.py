"""Resource windows, sensor extrema, and common observation mapping."""

from collections import defaultdict
from statistics import median

from inferyard.analysis.observations import Observations


def sample_time(sample):
    return (sample["read_started_ns"] + sample["read_finished_ns"]) // 2


def select_samples(row, samples, metric, endpoint):
    selected, excluded, reasons = [], 0, set()
    start, end = row.get("t_send_ns"), row.get("t_terminal_ns")
    for s in samples:
        if s["metric_name"] != metric or s["request_id"] != row["request_id"]:
            continue
        if (
            start is None or end is None or s["phase"] != "formal" or s["clock_id"] != row["clock_id"]
            or s["read_started_ns"] < start or s["read_finished_ns"] > end
        ):
            excluded += 1
        elif metric.startswith("service_") and any(
            s[k] != endpoint[k] for k in ("server_pid", "process_start_ticks")
        ):
            reasons.add("source_changed")
            excluded += 1
        elif s["value"] is None:
            reasons.add(s["missing_reason"])
            excluded += 1
        else:
            selected.append(s)
    return sorted(selected, key=sample_time), excluded, sorted(reasons)


def _span_coverage(row, selected):
    first = min(s["read_started_ns"] for s in selected)
    last = max(s["read_finished_ns"] for s in selected)
    duration = row["t_terminal_ns"] - row["t_send_ns"]
    return (first, last), ((last - first) / duration if duration > 0 else None)


def counter_delta(row, samples, metric, endpoint):
    selected, excluded, reasons = select_samples(row, samples, metric, endpoint)
    result = {
        "value": None,
        "interval": None,
        "coverage": None,
        "sample_count": len(selected),
        "excluded": excluded,
        "reason": None,
        "limitations": ["counter_interval_uses_read_midpoints", "coverage_is_endpoint_span"],
        "scale": None,
        "largest_sample_gap_ns": None,
    }
    if row["execution_state"] not in ("completed", "failed"):
        return {**result, "reason": "request_not_validly_executed"}
    if reasons:
        result["limitations"].extend(reasons)
        return {**result, "reason": reasons[0]}
    if len(selected) < 2:
        return {**result, "reason": "insufficient_counter_samples"}
    scale_key = "clock_ticks_per_second" if metric == "service_cpu_ticks" else "page_size_bytes"
    identities = {(s.get("boot_id"), s["source"], s.get(scale_key)) for s in selected}
    if len(identities) != 1 or None in next(iter(identities)):
        return {**result, "reason": "counter_source_or_scale_changed"}
    pairs = list(zip(selected, selected[1:], strict=False))
    if any(b["value"] < a["value"] for a, b in pairs) or (
        metric == "service_cpu_ticks"
        and any(b["raw_cpu"][k] < a["raw_cpu"][k] for a, b in pairs for k in ("user_ticks", "system_ticks"))
    ):
        return {**result, "reason": "counter_reset"}
    if any(b["read_started_ns"] < a["read_finished_ns"] for a, b in pairs):
        return {**result, "reason": "overlapping_counter_reads"}
    first, last = selected[0], selected[-1]
    left, right = sample_time(first), sample_time(last)
    if right <= left or row["t_terminal_ns"] <= row["t_send_ns"]:
        return {**result, "reason": "nonpositive_counter_interval"}
    coverage = (right - left) / (row["t_terminal_ns"] - row["t_send_ns"])
    result.update(
        value=last["value"] - first["value"],
        interval=(left, right),
        coverage=coverage,
        scale=first[scale_key],
        largest_sample_gap_ns=max(sample_time(b) - sample_time(a) for a, b in pairs),
    )
    if coverage < 1:
        result["limitations"].append("partial_request_window")
    return result


def baseline_rss(requests, samples, endpoint):
    starts = [r["t_send_ns"] for r in requests if r.get("t_send_ns") is not None]
    first_start = min(starts) if starts else None
    clocks = {r["clock_id"] for r in requests if r.get("clock_id")}
    values = [
        s["value"] for s in samples
        if starts and s["metric_name"] == "service_rss" and s["phase"] == "baseline"
        and s["request_id"] is None and s["clock_id"] in clocks
        and s["read_finished_ns"] <= first_start and s["value"] is not None
        and all(s[k] == endpoint[k] for k in ("server_pid", "process_start_ticks"))
    ]
    return median(values) if values else None


def reduce_resources(requests, samples, config):
    endpoint = config["endpoint"]
    baseline = baseline_rss(requests, samples, endpoint)
    indexed = defaultdict(list)
    for s in samples:
        indexed[s["request_id"], s["metric_name"]].append(s)
    result = []
    for row in requests:
        if not row.get("request_id"):
            continue
        values = {}
        valid = row["execution_state"] in ("completed", "failed")
        for metric, code, op in (("system_mem_available", "C01", min), ("service_rss", "C02", max)):
            selected, excluded, reasons = select_samples(row, indexed[row["request_id"], metric], metric, endpoint)
            usable = bool(selected and valid and "source_changed" not in reasons)
            item = {
                "value": op(s["value"] for s in selected) if usable else None,
                "sample_count": len(selected),
                "excluded": excluded,
                "reason": None if usable else "request_not_validly_executed" if not valid
                else "source_changed" if "source_changed" in reasons else "no_resource_samples",
                "limitations": ["sampled_extremum_not_instantaneous_peak", *reasons],
            }
            if usable:
                item["interval"], item["coverage"] = _span_coverage(row, selected)
                item["limitations"].append("coverage_is_sample_span_not_continuous_observation")
            values[code] = item
        c02 = values["C02"]
        values["C03"] = {
            **c02,
            "value": c02["value"] - baseline if c02["value"] is not None and baseline is not None else None,
            "reason": c02["reason"] or ("baseline_missing" if baseline is None else None),
        }
        cpu = counter_delta(row, indexed[row["request_id"], "service_cpu_ticks"], "service_cpu_ticks", endpoint)
        if cpu["value"] is not None:
            cpu["value"] /= cpu["scale"]
        if cpu["largest_sample_gap_ns"] is not None and cpu["largest_sample_gap_ns"] > config["telemetry"]["interval_ms"] * 2_000_000:
            cpu["limitations"].append("sampling_gap_exceeds_two_intervals")
        values["C04"] = cpu
        values["C05"] = {
            **cpu,
            "value": cpu["value"] * 1e9 / (cpu["interval"][1] - cpu["interval"][0]) * 100 if cpu["value"] is not None else None,
        }
        values["C06"] = {
            name: counter_delta(row, indexed[row["request_id"], name], name, endpoint)
            for name in ("system_swap_in", "system_swap_out")
        }
        result.append({"request_id": row["request_id"], "category": row["category"], "metrics": values})
    return {"baseline_rss_bytes": baseline, "requests": result}


def add_sensor_observations(output, requests, samples):
    requests = [r for r in requests if r.get("request_id")]
    if not requests:
        return
    grouped = {"temperature": {}, "frequency": {}}
    for s in samples:
        if s["metric_name"] in grouped:
            grouped[s["metric_name"]].setdefault((s["source"], s["semantics"]), {}).setdefault(s["request_id"], []).append(s)
    sources_by_metric = {m: sorted(srcs) for m, srcs in grouped.items()}
    for row in requests:
        valid = row["execution_state"] in ("completed", "failed")
        for metric, code, unit in (("temperature", "C07", "celsius"), ("frequency", "C08", "Hz")):
            sources = sources_by_metric[metric]
            if not sources:
                output.add(code, "observed_max", None, request=row["request_id"], category=row["category"], reason="sensor_evidence_unavailable", unit=unit)
            for source, semantics in sources:
                selected, excluded, reasons = select_samples(row, grouped[metric][source, semantics].get(row["request_id"], ()), metric, {})
                usable = bool(selected and valid and "source_changed" not in reasons)
                interval, coverage = _span_coverage(row, selected) if usable else (None, None)
                reason = (
                    "request_not_validly_executed" if not valid
                    else "source_changed" if "source_changed" in reasons
                    else reasons[0] if reasons else "no_sensor_samples_in_window"
                )
                ops = [("observed_max", max), *([("observed_min", min)] if metric == "frequency" else [])]
                for stat, op in ops:
                    output.add(
                        code, stat, op(s["value"] for s in selected) if usable else None,
                        request=row["request_id"], category=row["category"], source=source, unit=unit,
                        count=len(selected), excluded=excluded, reason=reason, interval=interval, coverage=coverage,
                        limits=[
                            semantics, "no_throttling_inference",
                            "sampled_extremum_not_instantaneous_peak",
                            "coverage_is_sample_span_not_continuous_observation",
                            *reasons,
                        ],
                    )


def build_resource_observations(run, workload_id, requests, samples, config, evidence, *, complete):
    reduced = reduce_resources(requests, samples, config)
    output = Observations(run, workload_id, evidence, complete=complete)
    for row in reduced["requests"]:
        metrics = row["metrics"]

        def add(code, stat, metric, *, value=None, use_value=False, reason=None, unit=None, row=row):
            return output.add(
                code, stat, value if use_value else metric["value"],
                category=row["category"], request=row["request_id"],
                count=metric["sample_count"], excluded=metric["excluded"],
                reason=reason or metric["reason"], limits=metric["limitations"],
                interval=metric.get("interval"), coverage=metric.get("coverage"), unit=unit,
            )

        for code, stat in (
            ("C01", "observed_min"),
            ("C02", "observed_peak"),
            ("C03", "peak_minus_idle_baseline"),
            ("C04", "observed_cpu_seconds"),
            ("C05", "observed_single_core_percent"),
        ):
            add(code, stat, metrics[code])
        cpu = metrics["C04"]
        add(
            "C04", "full_request_cpu_seconds", cpu, use_value=True,
            value=cpu["value"] if cpu["coverage"] == 1 else None,
            reason=cpu["reason"] or ("request_boundaries_not_covered" if cpu["coverage"] != 1 else None),
        )
        for name, m in metrics["C06"].items():
            add("C06", f"{name}_pages", m)
            add(
                "C06", f"{name}_bytes", m, use_value=True,
                value=m["value"] * m["scale"] if m["value"] is not None else None, unit="bytes",
            )
    add_sensor_observations(output, requests, samples)
    return reduced, output.items
