"""Per-process NVIDIA GPU memory, queried off the sampling loop.

``nvidia-smi`` takes tens to hundreds of milliseconds, so each query runs on a
single worker thread and its finished reading is emitted on the next resource
tick. The sampling loop never blocks on the subprocess.
"""

from __future__ import annotations

import math
import subprocess
import time
from collections.abc import Callable, Sequence
from concurrent.futures import ThreadPoolExecutor
from typing import TYPE_CHECKING, Protocol

from inferyard.errors import PreflightError
from inferyard.platforms.device_gpu import _no_window_flags, find_nvidia_smi
from inferyard.platforms.identity import process_start_ticks

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

COLLECTOR = "nvidia-gpu-memory.v1"
METRIC = "service_gpu_memory"
SOURCE = "nvidia-smi:query-compute-apps:used_memory"
QUERY_ARGS = ("--query-compute-apps=pid,used_memory", "--format=csv,noheader,nounits")
QUERY_TIMEOUT_S = 2.0
MIB = 1024 * 1024


def parse_compute_apps(stdout: str, pids: set[int]) -> tuple[int | None, str | None]:
    """Sum ``used_memory`` (MiB) of the attributed pids; ``[N/A]`` makes the total missing."""
    total = 0
    for line in stdout.splitlines():
        parts = [part.strip() for part in line.split(",")]
        if len(parts) != 2:
            continue
        try:
            pid = int(parts[0])
        except ValueError:
            continue
        if pid not in pids:
            continue
        try:
            mib = float(parts[1])
        except ValueError:
            return None, "per_process_memory_unavailable"
        if not math.isfinite(mib) or mib < 0:
            return None, "invalid_memory_value"
        total += int(mib * MIB)
    return total, None


def attributed_pids(pid: int, ticks: int, workers) -> set[int]:
    import psutil

    if process_start_ticks(pid) != ticks:
        raise PreflightError("source_changed")
    pids = {pid}
    for worker_pid, worker_ticks in workers:
        try:
            if process_start_ticks(worker_pid) == worker_ticks:
                pids.add(worker_pid)
        except PreflightError:
            continue
    try:
        pids.update(child.pid for child in psutil.Process(pid).children(recursive=True))
    except psutil.Error:
        pass
    return pids


class _SubprocessRun(Protocol):
    def __call__(
        self,
        args: Sequence[str],
        *,
        capture_output: bool = False,
        text: bool = False,
        timeout: float | None = None,
        check: bool = False,
        creationflags: int = 0,
    ) -> subprocess.CompletedProcess[str]: ...


class NvidiaGpuMemory:
    def __init__(
        self,
        *,
        executable: str | None = None,
        clock: Callable[[], int] = time.monotonic_ns,
        run: _SubprocessRun = subprocess.run,
    ) -> None:
        self.executable: str | None = find_nvidia_smi() if executable is None else executable
        self.clock, self.run, self.pending = clock, run, None
        self.executor: ThreadPoolExecutor | None = (
            ThreadPoolExecutor(1, thread_name_prefix="inferyard-gpu-memory") if self.executable else None
        )

    def collect(self, pid, ticks, workers, phase, request_id) -> list[dict]:
        """Return the reading finished since the last tick and start the next query."""
        if self.executor is None:
            return []
        samples: list[dict] = []
        if self.pending is not None:
            if not self.pending.done():
                return []
            samples.append(self.pending.result())
        self.pending = self.executor.submit(self.read, pid, ticks, tuple(workers), phase, request_id)
        return samples

    def close(self):
        if self.executor is not None:
            self.executor.shutdown(wait=False, cancel_futures=True)
            self.executor = None

    def read(
        self, pid: int, ticks: int, workers: Sequence[tuple[int, int]], phase: str, request_id: str | None
    ) -> JSONRecord:
        import psutil

        started, value, reason = self.clock(), None, None
        executable = self.executable
        if executable is None:
            reason = "source_unavailable"
        else:
            try:
                pids = attributed_pids(pid, ticks, workers)
                proc = self.run(
                    [executable, *QUERY_ARGS], capture_output=True, text=True,
                    timeout=QUERY_TIMEOUT_S, check=False, creationflags=_no_window_flags(),
                )
                if proc.returncode != 0:
                    reason = "source_unavailable"
                else:
                    value, reason = parse_compute_apps(proc.stdout, pids)
                if process_start_ticks(pid) != ticks:
                    value, reason = None, "source_changed"
            except subprocess.TimeoutExpired:
                reason = "source_timeout"
            except PreflightError, psutil.NoSuchProcess:
                reason = "source_changed"
            except OSError, psutil.Error, subprocess.SubprocessError:
                reason = "source_unavailable"
        return {
            "phase": phase, "request_id": request_id, "metric_name": METRIC,
            "value": None if reason else value, "unit": "bytes", "source": SOURCE,
            "read_started_ns": started, "read_finished_ns": self.clock(), "server_pid": pid,
            "process_start_ticks": ticks, "missing_reason": reason, "collector": COLLECTOR,
        }
