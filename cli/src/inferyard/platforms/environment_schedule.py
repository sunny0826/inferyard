"""Independent one-second environment polling and declared resource cadence."""

import asyncio
from concurrent.futures import ThreadPoolExecutor
import time

from inferyard.platforms.environment_projection import periodic_environment
from inferyard.platforms.identity import environment_snapshot


def advance(due, interval, now):
    due += interval
    if due < now:
        due += (int((now - due) // interval) + 1) * interval
    return due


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
                    for sample in [*fast_rows, *sampler.gpu_memory_samples(pid, ticks)]:
                        sampler.store.sample(sample)
                    temp_rows = await loop.run_in_executor(executor, sensors.collect, phase, req_id)
                    for sample in temp_rows:
                        sampler.store.sample(sample)
                else:
                    for sample in [
                        *sampler.collect(pid, ticks),
                        *sampler.gpu_memory_samples(pid, ticks),
                    ]:
                        sampler.store.sample(sample)
            if actual >= environment_due:
                snap_phase = sampler.phase
                consts = getattr(sampler, "environment_constants", None)
                env_raw = (
                    await loop.run_in_executor(executor, lambda c=consts: environment_snapshot(constants=c))
                    if executor is not None
                    else environment_snapshot(constants=consts)
                )
                observation = {
                    "monotonic_ns": time.monotonic_ns(),
                    "phase": snap_phase,
                    "snapshot": periodic_environment(env_raw),
                }
                sampler.store.observation("environment.jsonl", observation)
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
