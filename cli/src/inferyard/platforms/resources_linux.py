"""Read-only Linux cumulative counters with process/boot and conversion identities."""

import time
from pathlib import Path

from inferyard.errors import PreflightError
from inferyard.platforms.environment_observer import BaseResourceSampler
from inferyard.platforms.identity import process_start_ticks
from inferyard.platforms.sensors_linux import LinuxSensors

_SWAP_SPECS = (
    ("system_swap_in", "/proc/vmstat:pswpin", "pswpin"),
    ("system_swap_out", "/proc/vmstat:pswpout", "pswpout"),
)


def read_cpu(pid, ticks, proc_root):
    raw = (proc_root / str(pid) / "stat").read_text().rsplit(")", 1)[1].split()
    if int(raw[19]) != ticks:
        raise PreflightError("source_changed")
    user, system = int(raw[11]), int(raw[12])
    if min(user, system) < 0:
        raise ValueError("negative CPU counter")
    if process_start_ticks(pid, proc_root) != ticks:
        raise PreflightError("source_changed")
    return {"user_ticks": user, "system_ticks": system}


def read_swap(entries, key):
    values = [int(parts[1]) for parts in entries if len(parts) == 2 and parts[0] == key]
    if len(values) != 1 or values[0] < 0:
        raise ValueError("invalid swap counter")
    return values[0]


class ResourceSampler(BaseResourceSampler):
    collector_id = "linux-resource.v2"
    idle_rss_source = "/proc/<pid>/status:VmRSS:cycle_confirmed_idle"

    def __init__(
        self,
        store,
        config,
        *,
        proc_root=Path("/proc"),
        clock=time.monotonic_ns,
        ticks_per_second=None,
        page_size=None,
        sys_root=Path("/sys"),
    ):
        super().__init__(
            store, config, proc_root=proc_root, clock=clock, ticks_per_second=ticks_per_second
        )
        self._init_resource_sampler(
            sensors=LinuxSensors(sys_root, clock=clock),
            page_size=page_size,
            collector_extra={"swap_scope": "host_including_swap_and_zram_not_model_attribution"},
        )

    def counters(self, pid, ticks, *, capture="periodic"):
        cpu = self._read_cpu_counter(
            pid,
            ticks,
            capture,
            "/proc/<pid>/stat:utime+stime",
            lambda p, t: read_cpu(p, t, self.proc_root),
            check_tick_rate=True,
        )
        swaps = self._read_swap_counters(
            capture,
            read_source=lambda: [
                line.split() for line in (self.proc_root / "vmstat").read_text().splitlines()
            ],
            extract_value=lambda entries, _metric, key: read_swap(entries, key),
            specs=_SWAP_SPECS,
        )
        return [cpu, *swaps]
