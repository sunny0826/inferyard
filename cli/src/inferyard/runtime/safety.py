"""Opt-in frozen runtime safety checks; stopping is not a model failure."""

from __future__ import annotations

import asyncio
import inspect
import threading
import time
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Protocol

from inferyard._io import now_iso
from inferyard.contracts.environment_admission import admission
from inferyard.errors import PreflightError
from inferyard.platforms.external_cpu import MacExternalCpu, native_macos
from inferyard.platforms.resources import read_cpu
from inferyard.platforms.sensors_linux import LinuxSensors

if TYPE_CHECKING:
    from collections.abc import Awaitable, Callable

    from inferyard.contracts.json_digest import JSONRecord, JSONRows
    from inferyard.evidence.journal import TrialJournal

    class _SensorSource(Protocol):
        sources: JSONRows

        def collect(self, phase: str, key: str | None) -> JSONRows: ...
        def metadata(self) -> JSONRecord: ...


@dataclass(frozen=True)
class _SafetyReadings:
    rows: JSONRows
    environment: JSONRecord
    external: float | None
    external_error: OSError | ValueError | None
    has_pstate: bool
    pstate_observed: int | None


class ExternalCpu:
    def __init__(self, pid, ticks, root=Path("/proc")):
        self.pid, self.ticks, self.root = pid, ticks, root
        self.previous = None

    def sample(self):
        fields = (self.root / "stat").read_text().splitlines()[0].split()
        if fields[0] != "cpu" or len(fields) < 9:
            raise PreflightError("external_cpu_source_unavailable")
        values = [int(n) for n in fields[1:9]]
        if min(values) < 0:
            raise PreflightError("external_cpu_source_unavailable")
        process = read_cpu(self.pid, self.ticks, self.root)
        current = (
            sum(values), values[3] + values[4], process["user_ticks"] + process["system_ticks"],
        )
        previous, self.previous = self.previous, current
        if previous is None:
            return None
        total, idle, service = [a - b for a, b in zip(current, previous, strict=True)]
        if min(total, idle, service) < 0 or idle > total:
            raise PreflightError("external_cpu_counter_changed")
        return max(0, total - idle - service) / total * 100 if total else None


class SafetyGuard:
    def __init__(
        self,
        policy: JSONRecord,
        config: JSONRecord,
        environment: Callable[[], JSONRecord],
        *,
        sensors: _SensorSource | None = None,
        sys_root: Path = Path("/sys"),
        environment_admission: JSONRecord | None = None,
    ) -> None:
        self.policy, self.config, self.environment = policy, config, environment
        self.sys_root = sys_root
        self.environment_admission = environment_admission
        external_type = ExternalCpu
        if native_macos():
            from inferyard.platforms.sensors_macos import MacSensors

            external_type, default_sensors = MacExternalCpu, MacSensors
        else:
            default_sensors = LinuxSensors
        self._skip_boundary_smc = sensors is None and native_macos()
        self.sensors = sensors if sensors is not None else default_sensors()
        self.sensors.sources = [
            s for s in self.sensors.sources if s["metric_name"] == "temperature"
        ]
        self.last: JSONRecord | None = None
        self._collect_lock = threading.Lock()
        self.external = (
            external_type(
                config["endpoint"]["server_pid"], config["endpoint"]["process_start_ticks"]
            )
            if policy["max_external_cpu_percent"] is not None
            else None
        )

    def metadata(self):
        return {
            "policy": self.policy, "sensors": self.sensors.metadata(),
            "scope": "temperature_environment_and_host_busy_cpu_minus_service_cpu",
        }

    def collect_readings(self, *, periodic: bool = False, include_thermal: bool = False) -> _SafetyReadings:
        with self._collect_lock:
            rows = (
                []
                if (self._skip_boundary_smc and not periodic and not include_thermal)
                else self.sensors.collect("safety", None)
            )
            environment = self.environment() if self.policy["check_environment"] else {}
            external, external_error = None, None
            if self.external and (periodic or self.external.previous is None):
                try:
                    external = self.external.sample()
                except (OSError, ValueError) as exc:
                    external_error = exc
            has_pstate = "intel_pstate_no_turbo" in self.policy
            pstate_observed = None
            if has_pstate:
                source = "devices/system/cpu/intel_pstate/no_turbo"
                try:
                    with (self.sys_root / source).open() as stream:
                        raw = stream.read(16).strip()
                    if raw in ("0", "1"):
                        pstate_observed = int(raw)
                except OSError:
                    pass
            return _SafetyReadings(
                rows=rows,
                environment=environment,
                external=external,
                external_error=external_error,
                has_pstate=has_pstate,
                pstate_observed=pstate_observed,
            )

    def apply_readings(self, readings: _SafetyReadings) -> None:
        self.last = {
            "temperature_samples": readings.rows,
            "environment": readings.environment,
            "external_cpu_percent": None,
        }
        if readings.external_error is not None:
            raise PreflightError("external_cpu_source_unavailable") from readings.external_error
        external = readings.external
        self.last["external_cpu_percent"] = external
        if readings.has_pstate:
            source = "devices/system/cpu/intel_pstate/no_turbo"
            observed = readings.pstate_observed
            self.last["intel_pstate_no_turbo"] = {"source": source, "value": observed}
            if observed is None:
                raise PreflightError("intel_pstate_safety_source_unavailable")
            if observed != self.policy["intel_pstate_no_turbo"]:
                raise PreflightError("intel_pstate_safety_condition_changed")
        if external is not None and external > self.policy["max_external_cpu_percent"]:
            raise PreflightError("external_cpu_safety_threshold_reached")
        if self.policy["check_environment"]:
            if admission(
                self.config["conditions"], readings.environment, policy=self.environment_admission,
            )["blockers"]:
                raise PreflightError("environment_safety_condition_changed")

    def check(self, *, periodic: bool = False, include_thermal: bool = False) -> None:
        self.apply_readings(self.collect_readings(periodic=periodic, include_thermal=include_thermal))


_MONITOR_ERRORS = (
    OSError, RuntimeError, ValueError, TypeError, LookupError, ArithmeticError, AttributeError,
)


async def monitor(
    interval: float,
    check: Callable[[], Awaitable[None] | None],
    stop: Callable[[str], None],
    *,
    stop_event: asyncio.Event | None = None,
) -> None:
    """Run in the trial event loop; one stop callback, no automatic retry."""
    while True:
        if stop_event is None:
            await asyncio.sleep(interval)
        else:
            try:
                await asyncio.wait_for(stop_event.wait(), timeout=interval)
                return
            except TimeoutError:
                pass
        try:
            result = check()
            if inspect.isawaitable(result):
                await result
        except PreflightError as exc:
            stop(str(exc))
            return
        except _MONITOR_ERRORS:
            stop("runtime_safety_check_failed")
            return


class SafetyTrace:
    def __init__(self, store: TrialJournal, interval_seconds: float, *, clock: Callable[[], int] = time.monotonic_ns) -> None:
        self.store, self.clock = store, clock
        self.interval_ns = round(interval_seconds * 1e9)
        self.sequence, self.previous_periodic_start = 0, None

    def _record(
        self,
        started: int,
        utc: str,
        gap: int | None,
        periodic: bool,
        error: dict[str, str | None] | None,
        observation: JSONRecord | None,
    ) -> None:
        self.sequence += 1
        self.store.observation(
            "safety-checks.jsonl",
            {
                "definition": "safety_check_trace.v1", "run_id": self.store.run_id, "clock_id": self.store.clock_id,
                "sequence": self.sequence, "utc": utc, "check_started_ns": started, "check_finished_ns": self.clock(),
                "trigger": "periodic" if periodic else "boundary", "configured_interval_ns": self.interval_ns,
                "periodic_start_gap_ns": gap, "outcome": "error" if error else "passed",
                "error": error, "observation": observation,
            },
        )

    def _begin(self, periodic: bool) -> tuple[int, str, int | None]:
        started, utc, gap = self.clock(), now_iso(), None
        if periodic:
            if self.previous_periodic_start is not None:
                gap = started - self.previous_periodic_start
            self.previous_periodic_start = started
        return started, utc, gap

    def check[T](self, guard: Callable[[], T], safety: SafetyGuard, *, periodic: bool = False) -> T:
        started, utc, gap = self._begin(periodic)
        safety.last, error = None, None
        try:
            return guard()
        except BaseException as exc:
            error = {"type": type(exc).__name__, "reason": str(exc) if isinstance(exc, PreflightError) else None}
            raise
        finally:
            self._record(started, utc, gap, periodic, error, safety.last)

    async def check_async[R, T](
        self,
        collect: Callable[[], Awaitable[R]],
        evaluate: Callable[[R], T],
        safety: SafetyGuard,
        *,
        periodic: bool = False,
    ) -> T:
        started, utc, gap = self._begin(periodic)
        error, evaluated, recorded = None, False, False
        try:
            readings = await collect()
            safety.last = None
            evaluated = True
            return evaluate(readings)
        except asyncio.CancelledError:
            recorded = True
            raise
        except BaseException as exc:
            if not evaluated:
                safety.last = None
            error = {"type": type(exc).__name__, "reason": str(exc) if isinstance(exc, PreflightError) else None}
            raise
        finally:
            if not recorded:
                self._record(started, utc, gap, periodic, error, safety.last)
