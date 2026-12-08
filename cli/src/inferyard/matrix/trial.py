"""Execute one matrix trial through the node candidate pipeline and read its metrics."""

from __future__ import annotations

import asyncio
import json
import uuid
from dataclasses import dataclass, field
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard._io import atomic_write_json

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


@dataclass(frozen=True, slots=True)
class TrialOutcome:
    state: str
    reason: str | None = None
    run_path: str | None = None
    metrics: dict = field(default_factory=dict)


def metrics_from_report(document: dict) -> dict:
    """Project the single Studio run of a one-bundle job; missing values stay None."""
    runs = document.get("runs") or []
    if len(runs) != 1:
        return {}
    dashboard = runs[0].get("dashboard") or {}
    quality = dashboard.get("quality") or {}
    throughput = dashboard.get("throughput") or {}
    denominator = quality.get("denominator")
    return {
        "passed": quality.get("numerator") if denominator else None, "total": denominator or None,
        "decode_tokens_per_second": throughput.get("decode_tokens_per_second"),
        "output_tokens_per_second": throughput.get("output_tokens_per_second"),
        "peak_rss_bytes": dashboard.get("sampled_peak_rss_bytes"),
    }


def _resolve_engine_family(params: JSONRecord) -> str:
    family = str(params.get("engine_family") or "").strip().lower()
    if family:
        return family
    raw_path = params.get("engine_path")
    if isinstance(raw_path, str) and raw_path.strip():
        p = Path(raw_path)
        inst = p / "installation.json" if p.is_dir() else p
        if inst.name == "installation.json" and inst.is_file():
            try:
                doc = json.loads(inst.read_text(encoding="utf-8"))
                return str(doc.get("family") or "").strip().lower() if isinstance(doc, dict) else ""
            except (OSError, ValueError):
                return ""
    return ""


def unsupported_trial_reason(params: JSONRecord) -> str | None:
    if _resolve_engine_family(params) == "mlx-lm" and params.get("extra_args"):
        return "mlx_lm_extra_args_unsupported"
    return None


class NodeTrialExecutor:
    """Owns a private ServiceSupervisor so services never mix with a resident node agent."""

    def __init__(self, state_dir: Path):
        self.state_dir = state_dir
        self.supervisor = None
        self.lock = asyncio.Lock()

    async def open(self) -> None:
        from inferyard.node.service_supervisor import ServiceSupervisor

        self.supervisor = ServiceSupervisor(self.state_dir)
        await self._stop_owned()

    async def close(self) -> None:
        if self.supervisor is None:
            return
        await self._stop_owned()
        await self.supervisor.close()

    async def _stop_owned(self) -> None:
        """Stop services this matrix started earlier, verified by recorded process identity."""
        for record in self.supervisor.list():
            if record.get("status") in ("starting", "running"):
                await self._stop(record["service_id"])

    async def _stop(self, service_id: str) -> None:
        if (self.supervisor.services.get(service_id) or {}).get("status") not in (
            "starting", "running",
        ):
            return
        try:
            await self.supervisor.stop(service_id)
        except (RuntimeError, ValueError):
            pass

    async def _start_service(self, params: dict) -> tuple[str | None, str | None]:
        keys = (
            "model_path", "model_name", "engine_path", "engine_name", "engine_family",
            "context_size", "gpu_layers", "extra_args",
        )
        try:
            started = await self.supervisor.start({k: params[k] for k in keys if k in params})
        except (ValueError, OSError, RuntimeError) as exc:
            return None, str(exc) or "engine_start_failed"
        service_id = started["service_id"]
        ready_ev = (
            self.supervisor.ready_event(service_id)
            if hasattr(self.supervisor, "ready_event")
            else None
        )
        while True:
            record = self.supervisor.services.get(service_id) or {}
            status = record.get("status")
            if status == "running":
                return service_id, None
            if status != "starting":
                await self._stop(service_id)
                return None, str(record.get("error") or "engine_start_failed")
            if ready_ev is not None:
                try:
                    await asyncio.wait_for(ready_ev.wait(), timeout=0.2)
                except TimeoutError:
                    pass
            else:
                await asyncio.sleep(0.2)

    async def _acquire_service(self, params: JSONRecord) -> tuple[str | None, str | None]:
        if reason := unsupported_trial_reason(params):
            return None, reason
        if _resolve_engine_family(params) == "mlx-lm":
            return None, None
        return await self._start_service(params)

    async def __call__(self, job_dir: Path, params: JSONRecord) -> TrialOutcome:
        from inferyard.application.execution import execute_async
        from inferyard.node.job_orchestrator import (
            build_initial_candidate_record, run_candidate_job, validate_candidate_run_params,
        )

        job_dir.mkdir(parents=True, exist_ok=False)
        service_id, failure = await self._acquire_service(params)
        if failure is not None:
            return TrialOutcome("failed", failure)
        try:
            spec_params = (
                {**params, "reuse_service_id": service_id} if service_id is not None else dict(params)
            )
            spec = validate_candidate_run_params(spec_params)
            job_id = f"{job_dir.parent.name}-{uuid.uuid4().hex[:8]}"
            record = build_initial_candidate_record(job_id, spec, queued=False)

            def save(current: JSONRecord) -> None:
                atomic_write_json(job_dir / "job.json", current, mode=None, sync_parent=False)

            async def event(_name: str, _payload: JSONRecord) -> None:
                return None

            await run_candidate_job(
                state_dir=self.state_dir, job_dir=job_dir, spec=spec, record=record,
                supervisor=self.supervisor, executor=execute_async, exec_lock=self.lock,
                save_fn=save, event_fn=event,
            )
        finally:
            if service_id is not None:
                await self._stop(service_id)
            else:
                await self._stop_owned()
        state = record.get("state")
        if state == "cancelled":
            raise KeyboardInterrupt
        run_path = record.get("run_path")
        if state != "done":
            error = record.get("error") or {}
            return TrialOutcome("failed", str(error.get("code") or "trial_failed"), run_path)
        report = self.state_dir / "reports" / str(record["remote_report_id"]) / "studio.json"
        document = json.loads(report.read_text(encoding="utf-8"))
        return TrialOutcome("done", None, run_path, metrics_from_report(document))
