"""Phase-labelled native memory sampling and environment interference observations."""

from __future__ import annotations

import asyncio
import os
import platform
import time
from pathlib import Path

from inferyard.errors import PreflightError
from inferyard.platforms.environment_constants import periodic_environment
from inferyard.platforms.identity import environment_snapshot, memory_available, process_start_ticks


def memory_sample(phase, request_id, metric_name, value, source, started, finished, pid, ticks, reason):
    return {
        "phase": phase, "request_id": request_id, "metric_name": metric_name, "value": value,
        "unit": "bytes", "source": source, "read_started_ns": started, "read_finished_ns": finished,
        "server_pid": pid, "process_start_ticks": ticks, "missing_reason": reason,
    }


def bound_workers(config: dict | None) -> tuple[tuple[int, int], ...]:
    endpoint = config.get("endpoint") if isinstance(config, dict) else None
    if not isinstance(endpoint, dict):
        return ()
    binding_path, binding_sha = endpoint.get("binding_path"), endpoint.get("binding_sha256")
    if not binding_path and not binding_sha:
        return ()
    if not binding_path or not binding_sha:
        raise PreflightError("local_engine_binding_invalid")
    from inferyard.platforms.local_engines.assets import bound_json

    try:
        binding, _ = bound_json(binding_path, binding_sha)
    except PreflightError:
        raise
    except (OSError, ValueError) as exc:
        raise PreflightError("local_engine_json_unreadable") from exc
    service = binding.get("service") if isinstance(binding, dict) else None
    raw_workers = service.get("workers") if isinstance(service, dict) else None
    if not isinstance(raw_workers, list):
        raise PreflightError("local_engine_binding_invalid")
    root_pid = endpoint.get("server_pid")
    seen: set[int] = {root_pid} if type(root_pid) is int else set()
    workers: list[tuple[int, int]] = []
    for item in raw_workers:
        if not isinstance(item, dict):
            raise PreflightError("local_engine_binding_invalid")
        wpid, wticks = item.get("pid"), item.get("start_ticks")
        if type(wpid) is not int or wpid <= 0 or type(wticks) is not int or wticks <= 0:
            raise PreflightError("local_engine_binding_invalid")
        if wpid not in seen:
            seen.add(wpid)
            workers.append((wpid, wticks))
    return tuple(workers)


def _read_single_rss(
    pid: int, start_ticks: int, proc_root: Path = Path("/proc")
) -> tuple[int | None, str | None]:
    native_psutil = (os.name == "nt" or platform.system() == "Darwin") and proc_root == Path("/proc")
    if native_psutil:
        import psutil
    try:
        ticks_fn = (lambda: process_start_ticks(pid)) if native_psutil else (lambda: process_start_ticks(pid, proc_root))
        if ticks_fn() != start_ticks:
            return None, "source_changed"
        if native_psutil:
            value = psutil.Process(pid).memory_info().rss
        else:
            value = None
            for line in (proc_root / str(pid) / "status").read_text().splitlines():
                if line.startswith("VmRSS:"):
                    fields = line.split()
                    if len(fields) == 3 and fields[2] == "kB":
                        value = int(fields[1]) * 1024
        if ticks_fn() != start_ticks:
            return None, "source_changed"
        return (value, None) if type(value) is int and value >= 0 else (None, "sensor_unavailable")
    except (OSError, ValueError, PreflightError) as exc:
        _ = exc
        return None, "source_unavailable"
    except Exception as exc:
        if native_psutil and isinstance(exc, psutil.Error):
            return None, "source_unavailable"
        raise


def read_rss(
    pid: int, start_ticks: int, proc_root=Path("/proc"), *,
    workers: tuple[tuple[int, int], ...] = (),
) -> tuple[int | None, str | None]:
    total = 0
    for target_pid, target_ticks in ((pid, start_ticks), *workers):
        part, reason = _read_single_rss(target_pid, target_ticks, proc_root)
        if reason is not None or part is None:
            return None, reason
        total += part
    return total, None


def sample_memory(
    pid, start_ticks, phase, request_id, proc_root=Path("/proc"), *,
    workers: tuple[tuple[int, int], ...] = (),
) -> list[dict]:
    windows = os.name == "nt" and proc_root == Path("/proc")
    macos = platform.system() == "Darwin" and proc_root == Path("/proc")
    specs = (
        (
            "system_mem_available",
            "GlobalMemoryStatusEx:ullAvailPhys" if windows
            else "psutil:virtual_memory:available" if macos
            else "/proc/meminfo:MemAvailable",
        ),
        (
            "service_rss",
            "GetProcessMemoryInfo:WorkingSetSize" if windows
            else "psutil:Process.memory_info:rss" if macos
            else "/proc/<pid>/status:VmRSS",
        ),
    )
    samples = []
    for metric, source in specs:
        started = time.monotonic_ns()
        if metric == "service_rss":
            value, reason = read_rss(pid, start_ticks, proc_root, workers=workers)
        else:
            try:
                value, reason = memory_available(proc_root), None
            except PreflightError:
                value, reason = None, "sensor_unavailable"
        is_rss = metric == "service_rss"
        samples.append(
            memory_sample(
                phase, request_id, metric, value, source, started, time.monotonic_ns(),
                pid if is_rss else None, start_ticks if is_rss else None, reason,
            )
        )
    return samples


class Sampler:
    gpu_memory = True

    def __init__(self, store, config):
        self.store, self.config = store, config
        self.workers = bound_workers(config)
        self._gpu = self.request_id = self.failure = self.environment_constants = None
        self.phase, self.stopped = "probe", False

    def use_start_environment(self, snapshot):
        from inferyard.platforms.environment_constants import capture_constants

        self.environment_constants = capture_constants(snapshot)

    @property
    def stopped(self):
        return self._stopped

    @stopped.setter
    def stopped(self, value):
        self._stopped = value
        if hasattr(self, "_stop_event"):
            (self._stop_event.set if value else self._stop_event.clear)()

    async def wait(self, seconds):
        """Wake on stop without cancelling a collection already in progress."""
        if self.stopped:
            return
        if seconds <= 0:
            await asyncio.sleep(0)
            return
        if not hasattr(self, "_stop_event"):
            self._stop_event = asyncio.Event()
        try:
            await asyncio.wait_for(self._stop_event.wait(), timeout=seconds)
        except TimeoutError:
            pass

    def gpu_memory_samples(self, pid, ticks):
        if not self.gpu_memory or getattr(self, "proc_root", Path("/proc")) != Path("/proc"):
            return []
        if self._gpu is None:
            from inferyard.platforms.gpu_memory_nvidia import NvidiaGpuMemory

            self._gpu = NvidiaGpuMemory()
        return self._gpu.collect(pid, ticks, self.workers, self.phase, self.request_id)

    def close_gpu_memory(self):
        if self._gpu is not None:
            self._gpu.close()

    def set_phase(self, phase, request_id=None):
        self.phase, self.request_id = phase, request_id

    def collect(self, pid, ticks):
        return sample_memory(pid, ticks, self.phase, self.request_id, workers=self.workers)

    async def run(self):
        from inferyard.platforms.environment_observer import advance

        loop = asyncio.get_running_loop()
        interval = self.config["telemetry"]["interval_ms"] / 1000
        due = environment_due = loop.time()
        try:
            while not self.stopped:
                actual = loop.time()
                schedule = {
                    "scheduled_ns": int(due * 1e9), "actual_ns": int(actual * 1e9),
                    "late_ns": int(max(0, actual - due) * 1e9),
                }
                endpoint = self.config["endpoint"]
                pid, ticks = endpoint["server_pid"], endpoint["process_start_ticks"]
                for sample in [*self.collect(pid, ticks), *self.gpu_memory_samples(pid, ticks)]:
                    self.store.sample(sample)
                if actual >= environment_due:
                    self.store.observation(
                        "environment.jsonl",
                        {
                            "monotonic_ns": time.monotonic_ns(),
                            "phase": self.phase,
                            "snapshot": periodic_environment(
                                environment_snapshot(constants=self.environment_constants)
                            ),
                        },
                    )
                    environment_due = actual + 1
                self.store.flush_due()
                schedule["collector_work_ns"] = int((loop.time() - actual) * 1e9)
                self.store.observation("schedule.jsonl", schedule)
                due = advance(due, interval, loop.time())
                await self.wait(max(0, due - loop.time()))
        except Exception as exc:
            self.failure = exc
            raise
        finally:
            self.close_gpu_memory()
