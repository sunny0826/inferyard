"""Common environment observer for measured and resource-disabled v2 arms.

The observer remains enabled in both arms. ABBA measures only the incremental
resource collector perturbation; observer perturbation is not thereby measured.
"""

import os
import time
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard.errors import PreflightError
from inferyard.platforms.boundary_observer import BoundaryGuard
from inferyard.platforms.external_cpu import capture as capture_external_cpu
from inferyard.platforms.external_cpu import clock_ticks_per_second, read_boot_id
from inferyard.platforms.resources import resource_collector_id
from inferyard.platforms.telemetry import Sampler, memory_sample, read_rss, sample_memory


def observer_contract(interval_ms, *, collector="linux-resource.v2"):
    if collector not in ("linux-resource.v2", "macos-resource.v1"):
        raise ValueError("unknown resource collector")
    macos = collector == "macos-resource.v1"
    return {
        "kind": "macos-environment-observer.v1" if macos else "linux-environment-observer.v1",
        **({"collector": collector} if macos else {}),
        "environment_interval_ms": 1000,
        "external_cpu_interval_ms": interval_ms,
        "external_cpu_boundary": "request_end",
        "scope": "environment_identity_and_host_minus_bound_pid_cpu",
        "cost_scope": "present_in_both_arms_not_measured_by_incremental_abba",
    }


def _resolve_page_size(page_size):
    if page_size is None and hasattr(os, "sysconf"):
        try:
            page_size = os.sysconf("SC_PAGE_SIZE")
        except (OSError, ValueError):
            page_size = None
    return page_size if type(page_size) is int and page_size > 0 else None


class EnvironmentObserver(Sampler):
    async def run(self):
        from inferyard.platforms.environment_schedule import run_sampler

        await run_sampler(self)

    def __init__(
        self, store, config, *, proc_root=Path("/proc"), clock=time.monotonic_ns, ticks_per_second=None
    ):
        super().__init__(store, config)
        self.proc_root, self.clock = proc_root, clock
        rate = clock_ticks_per_second(proc_root) if ticks_per_second is None else ticks_per_second
        self.tick_rate = rate if type(rate) is int and rate > 0 else None
        try:
            self.boot_id = self.read_boot_id()
        except OSError, ValueError:
            self.boot_id = None
        collector = resource_collector_id(proc_root=proc_root)
        store.observe("observer", observer_contract(config["telemetry"]["interval_ms"], collector=collector), stage="prepare")
        self.boundary_guard = BoundaryGuard(store, config, proc_root=proc_root)

    def before_request(self):
        self.boundary_guard.observe(self.phase, self.request_id, "before_send")

    def read_boot_id(self):
        return read_boot_id(self.proc_root)

    def external(self, pid, ticks):
        self.store.observation(
            "external-cpu.jsonl",
            capture_external_cpu(
                pid, ticks, self.boot_id, self.tick_rate, self.phase, self.request_id, self.clock, self.proc_root
            ),
        )

    def collect(self, pid, ticks):
        self.external(pid, ticks)
        return []

    def _emit_boundary_samples(self, endpoint, capture):
        return

    def boundary(self, capture):
        started = self.clock()
        endpoint = self.config["endpoint"]
        if capture == "request_end":
            self.external(endpoint["server_pid"], endpoint["process_start_ticks"])
            self.boundary_guard.observe(self.phase, self.request_id, "after_terminal")
        self._emit_boundary_samples(endpoint, capture)
        self.store.observation(
            "schedule.jsonl",
            {
                "phase": self.phase,
                "request_id": self.request_id,
                "capture": capture,
                "read_started_ns": started,
                "read_finished_ns": self.clock(),
                "kind": "resource_boundary",
            },
        )


class BaseResourceSampler(EnvironmentObserver):
    """Shared cumulative CPU/swap/sensor sampler lifecycle for Linux and macOS."""

    collector_id: str = ""
    idle_rss_source: str = ""

    def _init_resource_sampler(self, *, sensors, page_size, collector_extra):
        self.page_size, self.sensors, self.process_lost = _resolve_page_size(page_size), sensors, False
        self.store.observe(
            "collector",
            {
                "schema_version": SCHEMA_VERSION,
                "collector": self.collector_id,
                "sensors": self.sensors.metadata(),
                "clock_ticks_per_second": self.tick_rate,
                "page_size_bytes": self.page_size,
                "interval_ms": self.config["telemetry"]["interval_ms"],
                "boot_id": self.boot_id,
                "cpu_scope": "bound_pid_all_threads_excludes_child_processes",
                "counter_timestamp": "read_interval_midpoint",
                "boundary_samples": "not_interpolated",
                **collector_extra,
            },
            stage="prepare",
        )

    def _counter_row(
        self, metric, source, value, reason, started, finished, capture, pid=None, ticks=None, raw_cpu=None
    ):
        cpu = metric == "service_cpu_ticks"
        return {
            "phase": self.phase,
            "request_id": self.request_id,
            "metric_name": metric,
            "value": value,
            "unit": "ticks" if cpu else "pages",
            "source": source,
            "read_started_ns": started,
            "read_finished_ns": finished,
            "server_pid": pid if cpu else None,
            "process_start_ticks": ticks if cpu else None,
            "missing_reason": reason,
            "collector": self.collector_id,
            "boot_id": self.boot_id,
            "clock_ticks_per_second": self.tick_rate if cpu else None,
            "page_size_bytes": None if cpu else self.page_size,
            "raw_cpu": raw_cpu,
            "capture": capture,
        }

    def _guarded_read(self, reader, *, track_lost=False):
        try:
            if self.boot_id is None:
                raise PreflightError("boot_identity_unavailable")
            if self.read_boot_id() != self.boot_id:
                raise PreflightError("source_changed")
            result = reader()
            if self.read_boot_id() != self.boot_id:
                raise PreflightError("source_changed")
            return result, None
        except PermissionError:
            return None, "permission_denied"
        except PreflightError as exc:
            reason = str(exc)
            if track_lost:
                self.process_lost |= reason == "source_changed"
            return None, reason
        except OSError:
            return None, "source_unavailable"
        except ValueError, IndexError, KeyError, OverflowError:
            return None, "invalid_counter"

    def _read_cpu_counter(self, pid, ticks, capture, source, read_raw_cpu, *, check_tick_rate=False):
        started = self.clock()

        def _read():
            if check_tick_rate and self.tick_rate is None:
                raise PreflightError("counter_scale_unavailable")
            if self.process_lost:
                raise PreflightError("source_changed")
            raw_cpu = read_raw_cpu(pid, ticks)
            return sum(raw_cpu.values()), raw_cpu

        pair, reason = self._guarded_read(_read, track_lost=True)
        value, raw_cpu = (None, None) if reason else pair
        return self._counter_row(
            "service_cpu_ticks", source, value, reason, started, self.clock(), capture, pid, ticks, raw_cpu
        )

    def _read_swap_counters(self, capture, *, read_source, extract_value, specs):
        started = self.clock()

        def _read():
            if self.page_size is None:
                raise PreflightError("counter_scale_unavailable")
            return read_source()

        snapshot, common_reason = self._guarded_read(_read)
        rows = []
        for metric, source, key in specs:
            value, reason = None, common_reason
            if reason is None:
                try:
                    value = extract_value(snapshot, metric, key)
                except PreflightError as exc:
                    reason = str(exc)
                except ValueError, IndexError, KeyError, OverflowError:
                    reason = "invalid_counter"
            rows.append((metric, source, None if reason else value, reason))
        finished = self.clock()
        return [self._counter_row(m, s, v, r, started, finished, capture) for m, s, v, r in rows]

    def collect(self, pid, ticks):
        self.external(pid, ticks)
        return [
            *sample_memory(pid, ticks, self.phase, self.request_id, self.proc_root, workers=self.workers),
            *self.counters(pid, ticks),
            *self.sensors.collect(self.phase, self.request_id),
        ]

    def idle_cycle_rss(self):
        endpoint = self.config["endpoint"]
        pid, ticks, started = endpoint["server_pid"], endpoint["process_start_ticks"], self.clock()
        value, reason = read_rss(pid, ticks, self.proc_root, workers=self.workers)
        self.store.sample(
            memory_sample(
                "residual", self.request_id, "service_rss", value, self.idle_rss_source,
                started, self.clock(), pid, ticks, reason,
            )
        )

    def _emit_boundary_samples(self, endpoint, capture):
        for sample in self.counters(endpoint["server_pid"], endpoint["process_start_ticks"], capture=capture):
            self.store.sample(sample)


class EnvironmentOnlySampler(EnvironmentObserver):
    """No resource metric samples; preserve the same observer as the on arm."""

    gpu_memory = False

    def __init__(self, store, config, **kwargs):
        super().__init__(store, config, **kwargs)
        store.observe(
            "collector",
            {
                "schema_version": SCHEMA_VERSION,
                "collector": "environment-only.v1",
                "scope": "resource_metrics_disabled_common_environment_observer_enabled",
            },
            stage="prepare",
        )
