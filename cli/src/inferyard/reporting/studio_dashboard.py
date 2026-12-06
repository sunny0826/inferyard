"""Dashboard cards for Studio; raw denominators and sample scopes stay intact."""

from collections import Counter

from inferyard.analysis.performance import distribution, request_timing

CATEGORIES = {
    "instruction": "指令遵循",
    "extraction": "信息提取",
    "qa": "知识问答",
    "math": "数学计算",
    "classification": "文本分类",
    "structured": "结构化输出",
}
COUNTS = ("numerator", "denominator", "excluded")
MIB = 1024**2


def _categories(summary):
    qualities = summary["quality"].get("Q01", {})
    rows, complete = [], []
    for key, label in CATEGORIES.items():
        if (values := qualities.get(key)) is None:
            continue
        rate = values["rate"]
        rows.append({"id": key, "label": label, "rate": {name: rate[name] for name in COUNTS}})
        complete.append(rate["value"] is not None)
    return rows, bool(rows) and all(complete)


def _latency(requests):
    measured = [
        v
        for row in requests
        if row["execution_state"] == "completed"
        and (v := request_timing(row)["L03"]["value"]) is not None
    ]
    stats = distribution(measured)
    return {
        "sample_count": stats["sample_count"],
        "excluded": len(requests) - len(measured),
        **{k: stats[k] for k in ("min", "p50", "p95", "max")},
    }


def _decode(requests):
    """Median engine-reported decode rate (L07) across completed requests."""
    rates = [request_timing(r)["L07"] for r in requests if r["execution_state"] == "completed"]
    values = [r["value"] for r in rates if r["value"] is not None]
    if values:
        return distribution(values)["p50"], None
    reasons = Counter(r["reason"] for r in rates if r["reason"])
    return None, reasons.most_common(1)[0][0] if reasons else "no_completed_requests"


def _memory(memory, metric):
    if memory["reason"] is not None:
        return None, memory["reason"]
    sources = memory[metric]
    if len(sources) > 1:
        return None, "multiple_sources"
    values = [v for v in sources.values() if v is not None]
    return (values[0] * MIB, None) if values else (None, "resource_samples_missing")


def _throughput(summary, requests):
    obs = {
        (m["metric_id"], m["statistic"]): m for m in summary.get("metric_observations", [])
    }
    rows = {}
    for code, key in (
        ("N01", "requests_per_second"),
        ("N04", "output_tokens_per_second"),
        ("N02", "goodput_per_second"),
    ):
        metric = obs.get((code, key))
        rows[key] = metric["value"] if metric is not None else None
        rows[key + "_reason"] = metric["missing_reason"] if metric is not None else "observation_missing"
    rows["decode_tokens_per_second"], rows["decode_tokens_per_second_reason"] = _decode(requests)
    return rows


def _output_intervals(summary):
    obs = summary.get("metric_observations", [])
    pooled = {
        m["statistic"]: m
        for m in obs
        if m["metric_id"] == "L05" and m["statistic"].startswith("pooled_")
    }
    request_count = len(
        {
            m["request_id"]
            for m in obs
            if m["metric_id"] == "L05"
            and m["statistic"].startswith("within_request_")
            and m["value"] is not None
        }
    )
    anchor = pooled.get("pooled_min")
    if anchor is None:
        return {
            "interval_count": 0,
            "request_count": request_count,
            "min": None,
            "p50": None,
            "p95": None,
            "p95_reason": "insufficient_samples",
            "max": None,
            "reason": "observation_missing",
        }
    count = anchor["sample_count"]
    return {
        "interval_count": count,
        **{s: pooled.get("pooled_" + s, {}).get("value") for s in ("min", "p50", "p95", "max")},
        "request_count": request_count,
        "p95_reason": "insufficient_samples" if count < 20 else None,
        "reason": anchor["missing_reason"],
    }


def dashboard_view(data, memory):
    categories, complete = _categories(data["summary"])
    peak, peak_reason = _memory(memory, "service_rss")
    available, available_reason = _memory(memory, "system_mem_available")
    return {
        "quality": {
            **{k: sum(row["rate"][k] for row in categories) for k in COUNTS},
            "complete": complete,
            "reason": None if complete else "quality_incomplete_or_not_applicable",
        },
        "categories": categories,
        "latency": _latency(data["requests"]),
        "sampled_peak_rss_bytes": peak,
        "sampled_peak_rss_reason": peak_reason,
        "sampled_minimum_available_bytes": available,
        "minimum_available_reason": available_reason,
        "throughput": _throughput(data["summary"], data["requests"]),
        "output_block_intervals": _output_intervals(data["summary"]),
    }
