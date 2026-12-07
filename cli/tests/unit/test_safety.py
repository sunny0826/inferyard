import asyncio
import time

import pytest

from inferyard.errors import PreflightError
from inferyard.runtime.safety import ExternalCpu, SafetyGuard, SafetyTrace, monitor


class Sensors:
    sources = [{"metric_name": "temperature"}]

    def __init__(self, value):
        self.value = value

    def collect(self, *args):
        return [{"value": self.value}]

    def metadata(self):
        return {}


def test_thermal_samples_recorded_without_stopping_and_environment_changes_stop():
    policy = {
        "check_environment": True,
        "max_external_cpu_percent": None,
    }
    conditions = {
        "ac_online": True,
        "governor": "powersave",
        "profile": "balanced",
        "epp": "balance_performance",
    }
    env = dict(conditions)
    sensors = Sensors(115)
    guard = SafetyGuard(policy, {"conditions": conditions}, lambda: env, sensors=sensors)
    guard.check()
    assert guard.last["temperature_samples"] == [{"value": 115}]
    sensors.value = None
    guard.check()
    assert guard.last["temperature_samples"] == [{"value": None}]
    sensors.value = 40
    env["ac_online"] = False
    with pytest.raises(PreflightError, match="environment_safety"):
        guard.check()


def test_async_monitor_offloads_slow_collect_without_blocking_event_loop():
    class _SlowSensors:
        sources = [{"metric_name": "temperature"}]

        def collect(self, *args):
            time.sleep(0.05)
            return [{"value": 45}]

        def metadata(self):
            return {}

    class _FakeStore:
        run_id = "r-async"
        clock_id = "monotonic"

        def __init__(self):
            self.rows = []

        def observation(self, name, payload):
            self.rows.append((name, payload))

    policy = {"check_environment": False, "max_external_cpu_percent": None}
    guard = SafetyGuard(policy, {"conditions": {}}, lambda: {}, sensors=_SlowSensors())
    store = _FakeStore()
    trace = SafetyTrace(store, 0.01)

    async def _run():
        ticks = 0
        stop_reasons = []

        async def _ticker():
            nonlocal ticks
            for _ in range(4):
                await asyncio.sleep(0.01)
                ticks += 1

        async def _check():
            await trace.check_async(
                lambda: asyncio.to_thread(guard.collect_readings, periodic=True),
                guard.apply_readings,
                guard,
                periodic=True,
            )

        mon = asyncio.create_task(monitor(0.01, _check, stop_reasons.append))
        await _ticker()
        await asyncio.sleep(0.06)
        mon.cancel()
        await asyncio.gather(mon, return_exceptions=True)
        return ticks, stop_reasons

    ticks, stop_reasons = asyncio.run(_run())
    assert ticks == 4
    assert stop_reasons == []
    assert any(row["outcome"] == "passed" and row["observation"]["temperature_samples"] == [{"value": 45}] for _, row in store.rows)


def test_safety_trace_check_async_collect_error_records_none_observation():
    class _FakeStore:
        run_id = "r-err"
        clock_id = "monotonic"

        def __init__(self):
            self.rows = []

        def observation(self, name, payload):
            self.rows.append((name, payload))

    guard = SafetyGuard({"check_environment": False, "max_external_cpu_percent": None}, {"conditions": {}}, lambda: {}, sensors=Sensors(50))
    guard.last = {"temperature_samples": [{"value": 50}]}
    store = _FakeStore()
    trace = SafetyTrace(store, 1.0)

    async def _failing_collect():
        raise PreflightError("disk_safety_budget_reached")

    with pytest.raises(PreflightError, match="disk_safety_budget_reached"):
        asyncio.run(trace.check_async(_failing_collect, guard.apply_readings, guard, periodic=True))

    assert len(store.rows) == 1
    _, row = store.rows[0]
    assert row["outcome"] == "error"
    assert row["error"]["reason"] == "disk_safety_budget_reached"
    assert row["observation"] is None

