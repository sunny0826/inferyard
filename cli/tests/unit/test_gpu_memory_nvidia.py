import subprocess
import threading
from types import SimpleNamespace

import pytest

from inferyard import SCHEMA_VERSION
from inferyard.contracts.validation import validate_document
from inferyard.errors import ContractError
from inferyard.node import job_live_tail
from inferyard.platforms import gpu_memory_nvidia
from inferyard.platforms.gpu_memory_nvidia import MIB, NvidiaGpuMemory, parse_compute_apps


def envelope(sample, seq=1):
    return {
        **sample,
        "schema_version": SCHEMA_VERSION,
        "run_id": "run-1",
        "experiment_id": "exp-1",
        "trial_id": "trial-1",
        "seq": seq,
        "clock_id": "clock-1",
        "utc": "2026-12-01T00:00:00+00:00",
    }


@pytest.fixture
def identity(monkeypatch):
    ticks = {100: 7, 200: 9}
    monkeypatch.setattr(gpu_memory_nvidia, "process_start_ticks", lambda pid: ticks[pid])
    monkeypatch.setattr(
        gpu_memory_nvidia,
        "attributed_pids",
        lambda pid, t, workers: {pid, *(w for w, _ in workers)},
    )
    return ticks


def test_parse_sums_only_attributed_processes():
    stdout = "100, 2048\n200, 512\n300, 9999\nbad line\n"
    assert parse_compute_apps(stdout, {100, 200}) == (2560 * MIB, None)
    assert parse_compute_apps("", {100}) == (0, None)


def test_parse_marks_wddm_not_available_as_missing():
    assert parse_compute_apps("100, [N/A]\n200, 512\n", {100, 200}) == (
        None,
        "per_process_memory_unavailable",
    )
    assert parse_compute_apps("100, [N/A]\n", {200}) == (0, None)


def test_collect_queries_off_loop_and_emits_valid_samples(identity):
    gate = threading.Event()

    def run(cmd, **kwargs):
        gate.wait(5)
        return SimpleNamespace(returncode=0, stdout="100, 1024\n200, 1024\n")

    gpu = NvidiaGpuMemory(executable="nvidia-smi", run=run)
    try:
        assert gpu.collect(100, 7, ((200, 9),), "formal", "case-1") == []
        # The query is still blocked: the sampling loop must not wait for it.
        assert gpu.collect(100, 7, ((200, 9),), "formal", "case-1") == []
        gate.set()
        gpu.pending.result(5)
        [sample] = gpu.collect(100, 7, ((200, 9),), "formal", "case-2")
    finally:
        gpu.close()
    assert sample["value"] == 2048 * MIB
    assert sample["request_id"] == "case-1"
    assert sample["server_pid"] == 100
    validate_document("sample", envelope(sample))


@pytest.mark.parametrize(
    ("run", "reason"),
    [
        (lambda cmd, **kw: SimpleNamespace(returncode=9, stdout=""), "source_unavailable"),
        (
            lambda cmd, **kw: (_ for _ in ()).throw(subprocess.TimeoutExpired(cmd, 2)),
            "source_timeout",
        ),
    ],
)
def test_read_failures_stay_missing(identity, run, reason):
    sample = NvidiaGpuMemory(executable="nvidia-smi", run=run).read(100, 7, (), "formal", None)
    assert (sample["value"], sample["missing_reason"]) == (None, reason)
    validate_document("sample", envelope(sample))


def test_restarted_service_is_not_attributed(identity):
    def run(cmd, **kwargs):
        identity[100] = 8
        return SimpleNamespace(returncode=0, stdout="100, 1024\n")

    sample = NvidiaGpuMemory(executable="nvidia-smi", run=run).read(100, 7, (), "formal", None)
    assert (sample["value"], sample["missing_reason"]) == (None, "source_changed")


def test_without_nvidia_smi_collects_nothing(monkeypatch):
    monkeypatch.setattr(gpu_memory_nvidia.shutil, "which", lambda name: None)
    gpu = NvidiaGpuMemory()
    assert gpu.collect(100, 7, (), "formal", None) == []
    gpu.close()


def test_gpu_sample_requires_process_identity(identity):
    run = lambda cmd, **kw: SimpleNamespace(returncode=0, stdout="")  # noqa: E731
    sample = NvidiaGpuMemory(executable="nvidia-smi", run=run).read(100, 7, (), "formal", None)
    with pytest.raises(ContractError):
        validate_document("sample", envelope({**sample, "server_pid": None}))


def test_remote_live_tail_forwards_gpu_memory():
    assert "service_gpu_memory" in job_live_tail._ALLOWED_METRICS


class FakeGpu:
    created = 0

    def __init__(self):
        FakeGpu.created += 1
        self.closed = False

    def collect(self, pid, ticks, workers, phase, request_id):
        return [{"metric_name": "service_gpu_memory", "server_pid": pid}]

    def close(self):
        self.closed = True


def test_windows_memory_sampler_loop_emits_gpu_memory(monkeypatch):
    """`windows-memory.v1` runs use the base Sampler loop, not run_sampler."""
    from inferyard.platforms import telemetry

    monkeypatch.setattr(gpu_memory_nvidia, "NvidiaGpuMemory", FakeGpu)
    monkeypatch.setattr(telemetry, "sample_memory", lambda *a, **kw: [])
    monkeypatch.setattr(telemetry, "environment_snapshot", lambda **kw: {})
    monkeypatch.setattr(telemetry, "periodic_environment", lambda snapshot: snapshot)

    class Store:
        def __init__(self):
            self.samples = []

        def sample(self, sample):
            self.samples.append(sample)
            sampler.stopped = True

        def observation(self, *args):
            pass

        def flush_due(self):
            pass

    store = Store()
    config = {
        "telemetry": {"interval_ms": 10},
        "endpoint": {"server_pid": 100, "process_start_ticks": 7},
    }
    sampler = telemetry.Sampler(store, config)
    import asyncio

    asyncio.run(sampler.run())
    assert store.samples == [{"metric_name": "service_gpu_memory", "server_pid": 100}]
    assert sampler._gpu.closed


def test_environment_only_arm_never_queries_gpu(monkeypatch):
    """The overhead off arm must stay free of resource samples."""
    from pathlib import Path

    from inferyard.platforms.environment_observer import EnvironmentOnlySampler

    FakeGpu.created = 0
    monkeypatch.setattr(gpu_memory_nvidia, "NvidiaGpuMemory", FakeGpu)
    sampler = object.__new__(EnvironmentOnlySampler)
    sampler._gpu, sampler.proc_root, sampler.workers = None, Path("/proc"), ()
    sampler.phase, sampler.request_id = "formal", None
    assert sampler.gpu_memory_samples(100, 7) == []
    assert FakeGpu.created == 0
