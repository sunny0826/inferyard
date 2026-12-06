"""Common environment observer, polling schedule, and native Linux/macOS/Windows samplers."""

from __future__ import annotations

import asyncio
import os
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard.errors import PreflightError
from inferyard.platforms.boundary_observer import BoundaryGuard
from inferyard.platforms.environment_constants import periodic_environment
from inferyard.platforms.external_cpu import (
    MACOS_TICKS_PER_SECOND, capture as capture_external_cpu, clock_ticks_per_second, read_boot_id,
    read_macos_cpu,
)
from inferyard.platforms.identity import environment_snapshot, process_start_ticks
from inferyard.platforms.resources import read_cpu, read_swap, resource_collector_id
from inferyard.platforms.telemetry import Sampler, memory_sample, read_rss, sample_memory

_LINUX_SWAP_SPECS = (
    ("system_swap_in", "/proc/vmstat:pswpin", "pswpin"),
    ("system_swap_out", "/proc/vmstat:pswpout", "pswpout"),
)
_MACOS_SOURCES = {
    "system_mem_available": "psutil:virtual_memory:available",
    "service_rss": "psutil:Process.memory_info:rss",
    "service_cpu_ticks": "psutil:Process.cpu_times:user+system",
    "system_swap_in": "host_statistics64:swapins",
    "system_swap_out": "host_statistics64:swapouts",
}
_MACOS_SWAP_SPECS = (
    ("system_swap_in", _MACOS_SOURCES["system_swap_in"], "pswpin"),
    ("system_swap_out", _MACOS_SOURCES["system_swap_out"], "pswpout"),
)
_WINDOWS_SOURCES = {
    "system_mem_available": "psutil:virtual_memory:available",
    "service_rss": "psutil:Process.memory_info:rss",
}
_WINDOWS_UNAVAILABLE = (
    "service_cpu_ticks", "system_swap_in", "system_swap_out", "temperature",
    "frequency", "gpu_utilization", "power", "energy",
)


def advance(due, interval, now):
    due += interval
    return due + (int((now - due) // interval) + 1) * interval if due < now else due


async def run_sampler(sampler):
    loop = asyncio.get_running_loop()
    interval = sampler.config["telemetry"]["interval_ms"] / 1000
    due = environment_due = loop.time()
    sensors = getattr(sampler, "sensors", None)
    offload = (
        hasattr(sampler, "collect_fast")
        and getattr(sampler, "clock", None) is time.monotonic_ns
        and getattr(sensors, "clock", None) is time.monotonic_ns
    )
    executor = ThreadPoolExecutor(max_workers=1, thread_name_prefix="iy-sampler") if offload else None
    try:
        while not sampler.stopped:
            actual = loop.time()
            resource_due = actual >= due
            if resource_due:
                schedule = {
                    "scheduled_ns": int(due * 1e9),
                    "actual_ns": int(actual * 1e9),
                    "late_ns": int(max(0, actual - due) * 1e9),
                }
                endpoint = sampler.config["endpoint"]
                pid, ticks = endpoint["server_pid"], endpoint["process_start_ticks"]
                if executor is not None:
                    phase, req_id, fast_rows = sampler.collect_fast(pid, ticks)
                    rows = [*fast_rows, *sampler.gpu_memory_samples(pid, ticks), *await loop.run_in_executor(executor, sensors.collect, phase, req_id)]
                else:
                    rows = [*sampler.collect(pid, ticks), *sampler.gpu_memory_samples(pid, ticks)]
                for sample in rows:
                    sampler.store.sample(sample)
            if actual >= environment_due:
                snap_phase, consts = sampler.phase, getattr(sampler, "environment_constants", None)
                env_raw = (
                    await loop.run_in_executor(executor, lambda c=consts: environment_snapshot(constants=c))
                    if executor is not None else environment_snapshot(constants=consts)
                )
                sampler.store.observation(
                    "environment.jsonl",
                    {"monotonic_ns": time.monotonic_ns(), "phase": snap_phase, "snapshot": periodic_environment(env_raw)},
                )
                environment_due = advance(environment_due, 1, loop.time())
            sampler.store.flush_due()
            if resource_due:
                schedule["collector_work_ns"] = int((loop.time() - actual) * 1e9)
                sampler.store.observation("schedule.jsonl", schedule)
                due = advance(due, interval, loop.time())
            await sampler.wait(max(0, min(due, environment_due) - loop.time()))
    except Exception as exc:
        sampler.failure = exc
        raise
    finally:
        if executor is not None:
            executor.shutdown(wait=True)
        sampler.close_gpu_memory()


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
        await run_sampler(self)

    def __init__(self, store, config, *, proc_root=Path("/proc"), clock=time.monotonic_ns, ticks_per_second=None):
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
            capture_external_cpu(pid, ticks, self.boot_id, self.tick_rate, self.phase, self.request_id, self.clock, self.proc_root),
        )

    def collect(self, pid, ticks):
        self.external(pid, ticks)
        return []

    def _emit_boundary_samples(self, endpoint, capture):
        return

    def boundary(self, capture):
        started, endpoint = self.clock(), self.config["endpoint"]
        if capture == "request_end":
            self.external(endpoint["server_pid"], endpoint["process_start_ticks"])
            self.boundary_guard.observe(self.phase, self.request_id, "after_terminal")
        self._emit_boundary_samples(endpoint, capture)
        self.store.observation("schedule.jsonl", {
            "phase": self.phase, "request_id": self.request_id, "capture": capture,
            "read_started_ns": started, "read_finished_ns": self.clock(), "kind": "resource_boundary",
        })


class BaseResourceSampler(EnvironmentObserver):
    """Shared cumulative CPU/swap/sensor sampler lifecycle for Linux and macOS."""

    collector_id: str = ""
    idle_rss_source: str = ""

    def _init_resource_sampler(self, *, sensors, page_size, collector_extra):
        self.page_size, self.sensors, self.process_lost = _resolve_page_size(page_size), sensors, False
        self.store.observe("collector", {
            "schema_version": SCHEMA_VERSION, "collector": self.collector_id,
            "sensors": self.sensors.metadata(), "clock_ticks_per_second": self.tick_rate,
            "page_size_bytes": self.page_size, "interval_ms": self.config["telemetry"]["interval_ms"],
            "boot_id": self.boot_id, "cpu_scope": "bound_pid_all_threads_excludes_child_processes",
            "counter_timestamp": "read_interval_midpoint", "boundary_samples": "not_interpolated",
            **collector_extra,
        }, stage="prepare")

    def _counter_row(self, metric, source, value, reason, started, finished, capture, pid=None, ticks=None, raw_cpu=None):
        cpu = metric == "service_cpu_ticks"
        return {
            "phase": self.phase, "request_id": self.request_id, "metric_name": metric,
            "value": value, "unit": "ticks" if cpu else "pages", "source": source,
            "read_started_ns": started, "read_finished_ns": finished,
            "server_pid": pid if cpu else None, "process_start_ticks": ticks if cpu else None,
            "missing_reason": reason, "collector": self.collector_id, "boot_id": self.boot_id,
            "clock_ticks_per_second": self.tick_rate if cpu else None,
            "page_size_bytes": None if cpu else self.page_size, "raw_cpu": raw_cpu, "capture": capture,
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
        return self._counter_row("service_cpu_ticks", source, value, reason, started, self.clock(), capture, pid, ticks, raw_cpu)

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
        self.store.sample(memory_sample(
            "residual", self.request_id, "service_rss", value, self.idle_rss_source,
            started, self.clock(), pid, ticks, reason,
        ))

    def _emit_boundary_samples(self, endpoint, capture):
        for sample in self.counters(endpoint["server_pid"], endpoint["process_start_ticks"], capture=capture):
            self.store.sample(sample)


class EnvironmentOnlySampler(EnvironmentObserver):
    """No resource metric samples; preserve the same observer as the on arm."""

    gpu_memory = False

    def __init__(self, store, config, **kwargs):
        super().__init__(store, config, **kwargs)
        store.observe("collector", {
            "schema_version": SCHEMA_VERSION,
            "collector": "environment-only.v1",
            "scope": "resource_metrics_disabled_common_environment_observer_enabled",
        }, stage="prepare")


class LinuxResourceSampler(BaseResourceSampler):
    collector_id = "linux-resource.v2"
    idle_rss_source = "/proc/<pid>/status:VmRSS:cycle_confirmed_idle"

    def __init__(
        self, store, config, *, proc_root=Path("/proc"), clock=time.monotonic_ns,
        ticks_per_second=None, page_size=None, sys_root=Path("/sys"),
    ):
        from inferyard.platforms.sensors_linux import LinuxSensors

        super().__init__(store, config, proc_root=proc_root, clock=clock, ticks_per_second=ticks_per_second)
        self._init_resource_sampler(
            sensors=LinuxSensors(sys_root, clock=clock), page_size=page_size,
            collector_extra={"swap_scope": "host_including_swap_and_zram_not_model_attribution"},
        )

    def counters(self, pid, ticks, *, capture="periodic"):
        cpu = self._read_cpu_counter(
            pid, ticks, capture, "/proc/<pid>/stat:utime+stime",
            lambda p, t: read_cpu(p, t, self.proc_root), check_tick_rate=True,
        )
        swaps = self._read_swap_counters(
            capture,
            read_source=lambda: [line.split() for line in (self.proc_root / "vmstat").read_text().splitlines()],
            extract_value=lambda entries, _metric, key: read_swap(entries, key),
            specs=_LINUX_SWAP_SPECS,
        )
        return [cpu, *swaps]


class MacResourceSampler(BaseResourceSampler):
    collector_id = "macos-resource.v1"
    idle_rss_source = _MACOS_SOURCES["service_rss"] + ":cycle_confirmed_idle"

    def __init__(
        self, store, config, *, proc_root=Path("/proc"), clock=time.monotonic_ns,
        ticks_per_second=None, page_size=None,
    ):
        from inferyard.platforms.sensors_macos import MacSensors

        if ticks_per_second not in (None, MACOS_TICKS_PER_SECOND):
            raise ValueError("macOS CPU counters require microsecond scale")
        super().__init__(store, config, proc_root=proc_root, clock=clock, ticks_per_second=MACOS_TICKS_PER_SECOND)
        self._init_resource_sampler(
            sensors=MacSensors(), page_size=page_size,
            collector_extra={
                "boot_source": "sysctl:kern.bootsessionuuid",
                "process_start_source": "psutil:macos:raw_kernel_starttime:microseconds",
                "swap_scope": "host_swap_excludes_compression_not_model_attribution",
            },
        )

    def _read_swap_snapshot(self):
        from inferyard.platforms.macos_native import swap_snapshot

        swap = swap_snapshot()
        if swap["page_size_bytes"] != self.page_size:
            raise PreflightError("counter_scale_changed")
        return swap

    @staticmethod
    def _extract_swap(swap, metric, key):
        if swap["source"][key] != _MACOS_SOURCES[metric]:
            raise PreflightError("source_changed")
        value = swap[key]
        if value is None:
            raise PreflightError("source_unavailable")
        if type(value) is not int or value < 0:
            raise ValueError("invalid swap counter")
        return value

    def counters(self, pid, ticks, *, capture="periodic"):
        cpu = self._read_cpu_counter(pid, ticks, capture, _MACOS_SOURCES["service_cpu_ticks"], read_macos_cpu)
        swaps = self._read_swap_counters(
            capture, read_source=self._read_swap_snapshot,
            extract_value=self._extract_swap, specs=_MACOS_SWAP_SPECS,
        )
        return [cpu, *swaps]

    def collect_fast(self, pid, ticks):
        self.external(pid, ticks)
        return (
            self.phase, self.request_id,
            [*sample_memory(pid, ticks, self.phase, self.request_id, workers=self.workers), *self.counters(pid, ticks)],
        )


class WindowsResourceSampler(Sampler):
    def __init__(self, store, config, *, proc_root=Path("/proc"), clock=time.monotonic_ns):
        if proc_root != Path("/proc"):
            raise ValueError("Windows resources require the native platform source")
        super().__init__(store, config)
        self.clock, self.process_lost = clock, False
        store.observe("collector", {
            "schema_version": SCHEMA_VERSION, "collector": "windows-resource.v1",
            "interval_ms": config["telemetry"]["interval_ms"], "sources": _WINDOWS_SOURCES,
            "rss_scope": "bound_pid_excludes_child_processes_and_gpu_memory",
            "process_start_source": "GetProcessTimes:creation_FILETIME_100ns_since_1601",
            "sensors": {
                "sources": [], "discovery_issues": [{"reason": "windows_resource_sensors_not_collected"}],
                "missing_metrics": ["temperature", "frequency", "power", "energy"],
            },
            "unavailable_metrics": {
                m: {"value": None, "missing_reason": "windows_resource_metric_not_collected"}
                for m in _WINDOWS_UNAVAILABLE
            },
            "limitations": [
                "sampled_memory_not_instantaneous_peak",
                "external_cpu_and_boundary_environment_not_collected",
                "strict_performance_comparison_not_qualified",
            ],
        }, stage="prepare")

    async def run(self):
        await run_sampler(self)

    def _read(self, metric, pid, ticks):
        import psutil

        try:
            if metric == "service_rss":
                value = 0
                for target_pid, target_ticks in ((pid, ticks), *self.workers):
                    if self.process_lost or process_start_ticks(target_pid) != target_ticks:
                        raise PreflightError("source_changed")
                    part = psutil.Process(target_pid).memory_info().rss
                    if process_start_ticks(target_pid) != target_ticks:
                        raise PreflightError("source_changed")
                    if type(part) is not int or part < 0:
                        return None, "invalid_memory_value"
                    value += part
            else:
                value = psutil.virtual_memory().available
            return (value, None) if type(value) is int and value >= 0 else (None, "invalid_memory_value")
        except psutil.AccessDenied, PermissionError:
            return None, "permission_denied"
        except PreflightError as exc:
            self.process_lost |= metric == "service_rss"
            return None, "source_changed" if str(exc) == "source_changed" else "source_unavailable"
        except psutil.NoSuchProcess:
            self.process_lost |= metric == "service_rss"
            return None, "source_unavailable"
        except psutil.Error, OSError:
            return None, "source_unavailable"

    def collect(self, pid, ticks):
        samples = []
        for metric, source in _WINDOWS_SOURCES.items():
            started, service = self.clock(), metric == "service_rss"
            value, reason = self._read(metric, pid, ticks)
            samples.append(memory_sample(
                self.phase, self.request_id, metric, value, source, started, self.clock(),
                pid if service else None, ticks if service else None, reason,
            ))
        return samples


RESOURCE_SAMPLERS = {
    "linux-resource.v2": LinuxResourceSampler,
    "macos-resource.v1": MacResourceSampler,
    "windows-resource.v1": WindowsResourceSampler,
}
