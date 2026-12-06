"""Native Darwin resource evidence with explicit units and unavailable sensors."""

import time
from pathlib import Path

from inferyard.errors import PreflightError
from inferyard.platforms.environment_observer import BaseResourceSampler
from inferyard.platforms.external_cpu_macos import TICKS_PER_SECOND, read_cpu
from inferyard.platforms.sensors_macos import MacSensors
from inferyard.platforms.telemetry import sample_memory

COLLECTOR = "macos-resource.v1"
SOURCES = {
    "system_mem_available": "psutil:virtual_memory:available",
    "service_rss": "psutil:Process.memory_info:rss",
    "service_cpu_ticks": "psutil:Process.cpu_times:user+system",
    "system_swap_in": "host_statistics64:swapins",
    "system_swap_out": "host_statistics64:swapouts",
}
_SWAP_SPECS = (
    ("system_swap_in", SOURCES["system_swap_in"], "pswpin"),
    ("system_swap_out", SOURCES["system_swap_out"], "pswpout"),
)


class ResourceSampler(BaseResourceSampler):
    collector_id = COLLECTOR
    idle_rss_source = SOURCES["service_rss"] + ":cycle_confirmed_idle"

    def __init__(
        self,
        store,
        config,
        *,
        proc_root=Path("/proc"),
        clock=time.monotonic_ns,
        ticks_per_second=None,
        page_size=None,
    ):
        if ticks_per_second not in (None, TICKS_PER_SECOND):
            raise ValueError("macOS CPU counters require microsecond scale")
        super().__init__(
            store, config, proc_root=proc_root, clock=clock, ticks_per_second=TICKS_PER_SECOND
        )
        self._init_resource_sampler(
            sensors=MacSensors(),
            page_size=page_size,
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
        if swap["source"][key] != SOURCES[metric]:
            raise PreflightError("source_changed")
        value = swap[key]
        if value is None:
            raise PreflightError("source_unavailable")
        if type(value) is not int or value < 0:
            raise ValueError("invalid swap counter")
        return value

    def counters(self, pid, ticks, *, capture="periodic"):
        cpu = self._read_cpu_counter(
            pid, ticks, capture, SOURCES["service_cpu_ticks"], read_cpu
        )
        swaps = self._read_swap_counters(
            capture,
            read_source=self._read_swap_snapshot,
            extract_value=self._extract_swap,
            specs=_SWAP_SPECS,
        )
        return [cpu, *swaps]

    def collect_fast(self, pid, ticks):
        self.external(pid, ticks)
        return (
            self.phase,
            self.request_id,
            [
                *sample_memory(pid, ticks, self.phase, self.request_id, workers=self.workers),
                *self.counters(pid, ticks),
            ],
        )
