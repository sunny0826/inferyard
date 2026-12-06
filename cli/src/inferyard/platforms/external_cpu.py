"""Raw host/process CPU evidence (Linux & macOS) and request-window assessment."""

import math
import os
import sys
import time
from pathlib import Path

from inferyard.errors import EvidenceError, PreflightError

SOURCE = "linux.proc.host_minus_bound_pid.v1"
MACOS_SOURCE = "macos.psutil.host_minus_bound_pid.v1"
MACOS_TICKS_PER_SECOND = 1_000_000


def native_macos(root=Path("/proc")):
    return sys.platform == "darwin" and root == Path("/proc")


def clock_ticks_per_second(root=Path("/proc")):
    return MACOS_TICKS_PER_SECOND if native_macos(root) else (os.sysconf("SC_CLK_TCK") if hasattr(os, "sysconf") else None)


def read_boot_id(root=Path("/proc")):
    if native_macos(root):
        from inferyard.platforms.macos_native import boot_id

        value = boot_id()
    else:
        value = (root / "sys/kernel/random/boot_id").read_text().strip()
    if not isinstance(value, str) or not value or len(value) > 128:
        raise ValueError("boot identity unavailable")
    return value


def external_cpu_row(source, phase, request, started, finished, pid, ticks, boot, hz, host, service, reason):
    return {
        "source": source, "phase": phase, "request_id": request, "read_started_ns": started,
        "read_finished_ns": finished, "server_pid": pid, "process_start_ticks": ticks,
        "boot_id": boot, "clock_ticks_per_second": hz, "host_ticks": host, "service_ticks": service,
        "missing_reason": reason,
    }


def _macos_ticks(value):
    if type(value) not in (int, float) or not math.isfinite(value) or value < 0:
        raise ValueError("invalid CPU counter")
    return int(value * MACOS_TICKS_PER_SECOND)


def read_macos_cpu(pid, start_ticks):
    from inferyard.platforms.macos_identity import process_start_ticks
    from inferyard.platforms.macos_native import psutil_module

    psutil = psutil_module()
    try:
        if process_start_ticks(pid) != start_ticks:
            raise PreflightError("source_changed")
        values = psutil.Process(pid).cpu_times()
        result = {"user_ticks": _macos_ticks(values.user), "system_ticks": _macos_ticks(values.system)}
        if process_start_ticks(pid) != start_ticks:
            raise PreflightError("source_changed")
        return result
    except psutil.AccessDenied as exc:
        raise PermissionError("permission_denied") from exc
    except psutil.Error as exc:
        raise PreflightError("source_unavailable") from exc


def capture_macos(pid, start_ticks, boot, hz, phase, request, clock):
    from inferyard.platforms.macos_native import boot_id, psutil_module

    started, host, service, reason = clock(), None, None, None
    psutil = psutil_module()
    try:
        if not boot or boot_id() != boot:
            raise PreflightError("boot_identity_changed")
        if hz != MACOS_TICKS_PER_SECOND or type(hz) is not int:
            raise ValueError("invalid CPU counter scale")
        values = psutil.cpu_times()
        host = [_macos_ticks(getattr(values, name)) for name in ("user", "nice", "system", "idle")]
        service = sum(read_macos_cpu(pid, start_ticks).values())
        if boot_id() != boot:
            raise PreflightError("boot_identity_changed")
    except PermissionError, psutil.AccessDenied:
        reason = "permission_denied"
    except PreflightError as exc:
        reason = str(exc)
    except OSError, psutil.Error:
        reason = "source_unavailable"
    except ValueError, AttributeError, OverflowError:
        reason = "invalid_counter"
    if reason:
        host = service = None
    return external_cpu_row(MACOS_SOURCE, phase, request, started, clock(), pid, start_ticks, boot, hz, host, service, reason)


class MacExternalCpu:
    """Safety guard with the same source validation as persisted macOS observations."""

    def __init__(self, pid, start_ticks):
        from inferyard.platforms.macos_native import boot_id

        self.pid, self.start_ticks, self.boot, self.previous = pid, start_ticks, boot_id(), None

    def sample(self):
        row = capture_macos(self.pid, self.start_ticks, self.boot, MACOS_TICKS_PER_SECOND, "safety", None, time.monotonic_ns)
        if row["missing_reason"]:
            raise PreflightError("external_cpu_source_unavailable:" + row["missing_reason"])
        previous, self.previous = self.previous, row
        if previous is None:
            return None
        result = reduce_external_cpu(
            [previous, row], {"server_pid": self.pid, "process_start_ticks": self.start_ticks}, interval_ms=86_400_000
        )["intervals"][-1]
        if result["missing_reason"]:
            raise PreflightError("external_cpu_counter_changed:" + result["missing_reason"])
        return result["value_percent"]


def capture(pid, ticks, boot, hz, phase, request, clock, root=Path("/proc")):
    if native_macos(root):
        return capture_macos(pid, ticks, boot, hz, phase, request, clock)
    from inferyard.platforms.resources import read_cpu

    started, host, service, reason = clock(), None, None, None
    try:
        if not boot or (root / "sys/kernel/random/boot_id").read_text().strip() != boot:
            raise PreflightError("boot_identity_changed")
        fields = (root / "stat").read_text().splitlines()[0].split()
        if len(fields) < 9 or fields[0] != "cpu":
            raise ValueError("invalid host CPU counters")
        host = [int(v) for v in fields[1:9]]
        if min(host) < 0 or type(hz) is not int or hz <= 0:
            raise ValueError("invalid CPU counter scale")
        values = read_cpu(pid, ticks, root)
        service = values["user_ticks"] + values["system_ticks"]
    except OSError, ValueError, IndexError, PreflightError:
        host = service = None
        reason = "external_cpu_source_unavailable_or_changed"
    return external_cpu_row(SOURCE, phase, request, started, clock(), pid, ticks, boot, hz, host, service, reason)


def reduce_external_cpu(records, endpoint, interval_ms):
    intervals, previous, last_start = [], None, -1
    source = records[0].get("source") if records and isinstance(records[0], dict) else SOURCE
    macos = source == MACOS_SOURCE
    for row in records:
        if (
            not isinstance(row, dict)
            or source not in (SOURCE, MACOS_SOURCE)
            or row.get("source") != source
            or any(type(row.get(k)) is not int or row[k] < 0 for k in ("read_started_ns", "read_finished_ns"))
            or row["read_finished_ns"] < row["read_started_ns"]
            or row["read_started_ns"] < last_start
        ):
            raise EvidenceError("invalid_external_cpu_record")
        last_start = row["read_started_ns"]
        if any(row.get(k) != endpoint[k] for k in ("server_pid", "process_start_ticks")):
            raise EvidenceError("external_cpu_process_binding_mismatch")
        host, service = row.get("host_ticks"), row.get("service_ticks")
        known = host is not None or service is not None
        if known and (
            not isinstance(host, list) or len(host) != (4 if macos else 8)
            or any(type(v) is not int or v < 0 for v in host)
            or type(service) is not int or service < 0
            or row.get("missing_reason") is not None
            or not isinstance(row.get("boot_id"), str) or not row["boot_id"]
            or type(row.get("clock_ticks_per_second")) is not int or row["clock_ticks_per_second"] <= 0
            or (macos and row["clock_ticks_per_second"] != MACOS_TICKS_PER_SECOND)
        ):
            raise EvidenceError("invalid_external_cpu_counters")
        reason, value, left = "baseline_only", None, None
        at = (row["read_started_ns"] + row["read_finished_ns"]) // 2
        if not known:
            reason = row.get("missing_reason") or "source_unavailable"
        elif previous is not None:
            left = (previous["read_started_ns"] + previous["read_finished_ns"]) // 2
            if previous.get("host_ticks") is None:
                reason = "previous_sample_missing"
            elif any(row[k] != previous[k] for k in ("boot_id", "clock_ticks_per_second")):
                reason = "counter_identity_changed"
            elif at <= left:
                reason = "nonpositive_interval"
            elif at - left > interval_ms * 2_000_000:
                reason = "sampling_gap"
            else:
                deltas = [a - b for a, b in zip(host, previous["host_ticks"], strict=True)]
                service_delta, total = service - previous["service_ticks"], sum(deltas)
                busy = total - deltas[3] - (0 if macos else deltas[4])
                if min(*deltas, service_delta) < 0:
                    reason = "counter_regression"
                elif total == 0:
                    reason = "zero_host_interval"
                elif service_delta > busy:
                    reason = "host_process_counter_skew"
                else:
                    value, reason = (busy - service_delta) / total * 100, None
        intervals.append({
            "start_ns": left, "end_ns": at, "value_percent": value, "missing_reason": reason,
            "phase": row.get("phase"), "request_id": row.get("request_id"),
        })
        previous = row
    values = [r["value_percent"] for r in intervals if r["value_percent"] is not None]
    return {
        "source": source, "intervals": intervals, "sample_count": len(records),
        "valid_intervals": len(values), "observed_max_percent": max(values, default=None),
        "comparison_eligible": False,
        "limitations": [
            "host_capacity_percent_not_single_core_percent",
            "host_busy_minus_bound_pid_includes_collector_kernel_and_other_work",
            "darwin_user_nice_system_idle_seconds_converted_to_microseconds"
            if macos else "iowait_excluded_guest_not_double_counted",
            "service_children_not_subtracted",
            "sequential_reads_not_atomic_no_negative_clamping",
            "request_coverage_and_frozen_threshold_assessed_separately",
        ],
    }


def assess_windows(reduction, requests, policy):
    rows = []
    for request in requests:
        left, right = request.get("t_send_ns"), request.get("t_terminal_ns")
        reasons, values, spans = set(), [], []
        if policy is None:
            reasons.add("external_load_tolerance_not_frozen")
        if type(left) is not int or type(right) is not int or right <= left:
            reasons.add("request_interval_unavailable")
            coverage, duration = 0, None
        else:
            duration = right - left
            for interval in reduction["intervals"]:
                a, b = interval["start_ns"], interval["end_ns"]
                if a is None or b <= left or a >= right or interval["value_percent"] is None:
                    continue
                if policy and b - a > policy["max_external_interval_seconds"] * 1e9:
                    reasons.add("external_load_interval_too_wide")
                    continue
                values.append(interval["value_percent"])
                spans.append((max(a, left), min(b, right)))
            coverage, cursor = 0, left
            for a, b in sorted(spans):
                if b > max(cursor, a):
                    coverage += b - max(cursor, a)
                cursor = max(cursor, b)
            if coverage != duration:
                reasons.add("external_load_request_coverage_incomplete")
            if policy and any(v > policy["max_external_cpu_percent"] for v in values):
                reasons.add("external_load_frozen_tolerance_exceeded")
        rows.append({
            "request_id": request["request_id"], "execution_state": request["execution_state"],
            "covered_ns": coverage, "duration_ns": duration,
            "coverage_ratio": coverage / duration if duration else None,
            "observed_max_percent": max(values, default=None),
            "observed_intervals": len(values), "eligible": not reasons, "reasons": sorted(reasons),
        })
    return {
        "policy": policy, "requests": rows,
        "all_requests_eligible": bool(rows) and all(r["eligible"] for r in rows),
        "limitations": [
            "threshold_applies_to_bracketing_interval_averages_not_instantaneous_load",
            "cross_request_intervals_are_not_independent_observations",
            "not_full_environment_or_performance_comparison_authorization",
        ],
    }
