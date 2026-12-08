"""Control-plane RPC routing onto local node capabilities."""

from __future__ import annotations

import asyncio
import inspect
import time
from contextlib import suppress
from contextvars import ContextVar
from dataclasses import asdict
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard import __version__
from inferyard.contracts import node_protocol as protocol
from inferyard.node._common import SAFE_ID_CHARS, read_json_dict
from inferyard.node.diagnostics import sanitize_text
from inferyard.node.engine_ops import find_uv
from inferyard.node.engine_venv import install_managed_venv
from inferyard.node.model_roots import ModelRoots
from inferyard.node.report_export import (
    export_report, iter_job_run_dirs, list_reports, valid_report_id,
)
from inferyard.node.rpc_helpers import (
    annotate_scanned_assets,
    clean_workspace_target,
    delete_node_asset,
    managed_clean,
)
from inferyard.node.workspace_root import load_workspaces, save_workspace

if TYPE_CHECKING:
    from collections.abc import Mapping

    from inferyard.contracts.json_digest import JSONRecord, JSONValue
    from inferyard.node.download_manager import NodeDownloadManager
    from inferyard.node.job_runner import JobRunner
    from inferyard.node.runtime_migrate import RuntimeMigrator
    from inferyard.node.service_supervisor import ServiceSupervisor


class RPCError(RuntimeError):
    def __init__(self, code: str, message: str, details: dict | None = None):
        super().__init__(message)
        self.code, self.message, self.details = code, message, details

    def as_dict(self) -> dict:
        return {"code": self.code, "message": self.message, **({"details": self.details} if self.details else {})}


def _engine_destination(workspace: Path, params: dict) -> Path:
    family, release = params["family"], params["release_id"]
    if not all(isinstance(v, str) and v and set(v) <= SAFE_ID_CHARS for v in (family, release)):
        raise ValueError("invalid engine family or release_id")
    out_name = params.get("out_name")
    if isinstance(out_name, str) and (cleaned := out_name.strip()):
        if cleaned in (".", "..") or not (set(cleaned) <= SAFE_ID_CHARS):
            raise ValueError("invalid engine out_name")
        return workspace / "engines" / cleaned
    return workspace / "engines" / f"{family}-{release}"


def _uses_managed_venv(params: dict) -> bool:
    mode = str(params.get("install_mode") or "").strip()
    return mode == "managed_venv" or (not mode and bool(params.get("packages") or params.get("wheel_urls")))


OWNED_UPGRADE: ContextVar[asyncio.Future | None] = ContextVar("owned_upgrade", default=None)
_BLOCKED_DURING_UPGRADE = frozenset({
    protocol.METHOD_NODE_CLI_UPGRADE, protocol.METHOD_NODE_MIGRATE_RUNTIME,
    protocol.METHOD_NODE_DOWNLOAD_START, protocol.METHOD_JOB_START, protocol.METHOD_SERVICE_START,
    protocol.METHOD_NODE_ASSET_DELETE, protocol.METHOD_WORKSPACE_CLEAN,
    protocol.METHOD_NODE_WORKSPACE_SET,
})


class NodeRPC:
    def __init__(
        self,
        state_dir: Path,
        supervisor: ServiceSupervisor | None,
        jobs: JobRunner | None,
        downloads: NodeDownloadManager | None = None,
        *,
        migrator: RuntimeMigrator | None = None,
    ) -> None:
        resolved = state_dir.expanduser().resolve()
        self.state_dir = resolved
        self.supervisor = supervisor
        self.jobs = jobs
        self.downloads = downloads
        self.migrator = migrator
        self.model_roots = ModelRoots(resolved, resolved / "workspace")
        self._apply_workspace(*load_workspaces(resolved))
        self.restart_requested = False
        self.upgrade_task: asyncio.Future[dict[str, str]] | None = None

    def _apply_workspace(self, current: Path, previous: list[Path]) -> None:
        self.workspace, self.previous_workspaces = current, previous
        with suppress(OSError):
            (current / "engines").mkdir(parents=True, exist_ok=True)
        self.model_roots.primary = (current / "models").absolute()
        if self.downloads is not None:
            self.downloads.workspace = current.absolute()
            self.downloads.previous_workspaces = previous

    def _workspaces(self) -> list[Path]:
        return [self.workspace.absolute(), *self.previous_workspaces]

    def _engine_roots(self) -> list[Path]:
        return [self.workspace / "engines", *(p / "engines" for p in self.previous_workspaces if (p / "engines").is_dir())]

    def _set_workspace(self, params: dict) -> dict:
        self._require_idle()
        self._apply_workspace(*save_workspace(self.state_dir, params.get("path")))
        return self.model_roots.get()

    def _download_manager(self) -> NodeDownloadManager:
        if self.downloads is None:
            from inferyard.node.download_manager import NodeDownloadManager

            self.downloads = NodeDownloadManager(
                self.state_dir, self.workspace, supervisor=self.supervisor, jobs=self.jobs
            )
            self.downloads.previous_workspaces = self.previous_workspaces
        return self.downloads

    def _require_no_active_jobs(self) -> None:
        if getattr(self.jobs, "has_active_jobs", lambda: False)():
            raise RPCError("run_active", "benchmark run is active on this node")

    async def call(self, method: str, params: dict):
        from inferyard.provisioning.preparation_io import PreparationError

        try:
            return await self._call(method, params)
        except RPCError:
            raise
        except PreparationError as exc:
            raise RPCError(exc.reason, exc.reason, details=exc.details) from exc
        except (KeyError, TypeError, ValueError) as exc:
            raise RPCError("invalid_params", sanitize_text(str(exc), limit=512, single_line=True) or "invalid RPC parameters") from exc
        except (OSError, RuntimeError) as exc:
            raise RPCError("operation_failed", sanitize_text(str(exc), limit=512, single_line=True) or type(exc).__name__) from exc

    async def _cli_upgrade(self, params: JSONRecord) -> dict[str, str]:
        from inferyard.node.cli_upgrade import upgrade_cli

        self._require_idle()
        task = asyncio.ensure_future(
            asyncio.to_thread(
                upgrade_cli, params, uv_path=self._joined_uv(), state_dir=self.state_dir
            )
        )
        task.add_done_callback(self._upgrade_finished)
        self.upgrade_task = task
        OWNED_UPGRADE.set(task)
        return await asyncio.shield(task)

    async def _service_start(self, params: dict):
        if "plan" in params or "serve_plan" in params:
            raise RPCError("invalid_params", "pre-built serve plans are not accepted over RPC")
        return await self.supervisor.start(params)

    async def _service_stop(self, params: dict):
        self._require_no_active_jobs()
        return await self.supervisor.stop(params["service_id"], timeout=float(params.get("timeout_seconds", 5)))

    async def _asset_delete_rpc(self, params: dict):
        self._require_no_active_jobs()
        return await asyncio.to_thread(self._asset_delete, params)

    def _has_active_downloads(self) -> bool:
        mgr = self._download_manager()
        has_active = getattr(mgr, "has_active", None)
        if callable(has_active):
            return bool(has_active())
        return any(d.get("finished_at") is None for d in mgr.list())

    def _require_migration_safe(self) -> None:
        if (self.upgrade_task is not None and not self.upgrade_task.done()) or self.restart_requested:
            raise RPCError("upgrade_in_progress", "CLI upgrade is in progress on this node")
        if getattr(self, "active_run", None) is not None:
            raise RPCError("run_active", "benchmark run is active on this node")
        self._require_no_active_jobs()
        if self._has_active_downloads():
            raise RPCError("run_active", "download is active on this node")

    async def _migrate_runtime(self, params: JSONRecord) -> JSONRecord:
        from inferyard.node.runtime_migrate import RuntimeMigrator, reject_forbidden_params

        reject_forbidden_params(params)
        if (params.get("action") or "stage_and_probe") != "rollback":
            self._require_migration_safe()
        if self.migrator is None:
            self.migrator = RuntimeMigrator(self.state_dir)
        records = self.supervisor.list() if self.supervisor is not None else ()
        running = [
            str(rec["service_id"]) for rec in records
            if rec.get("status") in ("starting", "running") and isinstance(rec.get("service_id"), str)
        ]
        return await asyncio.to_thread(self.migrator.dispatch, params, running_service_ids=running)

    async def _call(self, method: str, params: JSONRecord) -> Mapping[str, JSONValue]:
        upgrading = self.upgrade_task is not None and not self.upgrade_task.done()
        if method in _BLOCKED_DURING_UPGRADE and (upgrading or self.restart_requested):
            raise RPCError("upgrade_in_progress", "CLI upgrade is in progress on this node")
        handlers = {
            protocol.METHOD_NODE_PING: lambda p: {
                "ok": True, "cli_version": __version__,
                "autostart_installed": (self.state_dir / "autostart.json").exists(),
                "ts": time.time(),
            },
            protocol.METHOD_NODE_MODEL_ROOTS_GET: lambda p: self.model_roots.get(),
            protocol.METHOD_NODE_MODEL_ROOTS_SET: self.model_roots.set,
            protocol.METHOD_NODE_WORKSPACE_SET: lambda p: asyncio.to_thread(self._set_workspace, p),
            protocol.METHOD_NODE_DOWNLOAD_START: lambda p: self._download_manager().start(p),
            protocol.METHOD_NODE_DOWNLOAD_LIST: lambda p: {"downloads": self._download_manager().list()},
            protocol.METHOD_NODE_DOWNLOAD_CANCEL: lambda p: self._download_manager().cancel(p["task_id"]),
            protocol.METHOD_NODE_ASSET_DELETE: self._asset_delete_rpc,
            protocol.METHOD_NODE_DEVICE_CHECK: self._device_check,
            protocol.METHOD_NODE_ASSETS_SCAN: self._assets_scan,
            protocol.METHOD_NODE_CLI_UPGRADE: self._cli_upgrade,
            protocol.METHOD_NODE_MIGRATE_RUNTIME: self._migrate_runtime,
            protocol.METHOD_SERVICE_LIST: lambda p: {"services": self.supervisor.list()},
            protocol.METHOD_SERVICE_START: self._service_start,
            protocol.METHOD_SERVICE_STOP: self._service_stop,
            protocol.METHOD_SERVICE_LOGS: lambda p: self.supervisor.logs(
                p["service_id"], limit=int(p.get("limit_bytes", 65536)),
                max_lines=int(p["max_lines"]) if p.get("max_lines") else None,
            ),
            protocol.METHOD_JOB_LIST: lambda p: {"jobs": self.jobs.list()},
            protocol.METHOD_JOB_START: lambda p: self.jobs.start_request(p),
            protocol.METHOD_JOB_CANCEL: lambda p: self.jobs.cancel(
                p["job_id"], force=p.get("force") is True,
                drain_timeout=float(p.get("drain_timeout_seconds", 30)),
            ),
            protocol.METHOD_JOB_PROGRESS: lambda p: self.jobs.progress(p["job_id"]),
            protocol.METHOD_JOB_SPEED_RESULT: lambda p: self.jobs.speed_result(p["job_id"]),
            protocol.METHOD_REPORT_LIST: lambda p: {"reports": list_reports(self.state_dir / "reports")},
            protocol.METHOD_REPORT_EXPORT: self._export_report,
            protocol.METHOD_WORKSPACE_CLEAN: lambda p: asyncio.to_thread(self._clean, p),
        }
        handler = handlers.get(method)
        if handler is None:
            raise RPCError("method_not_found", method)
        result = handler(params)
        return await result if inspect.isawaitable(result) else result

    async def _export_report(self, params: dict) -> dict:
        run_path, run_paths, report_path = params.get("run_path"), params.get("run_paths"), params.get("report_path")
        from_job_records = False
        report_id = params.get("remote_report_id") or params.get("report_id")
        if not (run_path or run_paths or report_path) and isinstance(report_id, str):
            if not valid_report_id(report_id):
                raise RPCError("invalid_params", "invalid report_id")
            candidate_report = self.state_dir / "reports" / report_id
            if (candidate_report / "studio.json").is_file():
                report_path = str(candidate_report)
            elif resolved := self._resolve_job_run_paths(report_id):
                run_paths, from_job_records = resolved, True
            else:
                report_path = str(candidate_report)
        exported = await asyncio.to_thread(
            export_report, state_dir=self.state_dir, run_path=run_path, run_paths=run_paths,
            report_path=report_path, out=params.get("out"),
            allowed_input_roots=None if from_job_records else (self.state_dir, self.workspace),
            allowed_output_roots=(self.state_dir / "reports", self.workspace / "reports"),
        )
        if report_path and params.get("out") is None and (prov := read_json_dict(Path(report_path) / "provenance.json")):
            src_paths = exported.get("remote_run_paths") or []
            if prov.get("verified_from_raw") and src_paths and all(Path(p).is_dir() for p in src_paths):
                exported.update(verified_from_raw=True, verification="raw_evidence")
            if isinstance(prov.get("exclusivity"), str) and prov["exclusivity"]:
                exported["exclusivity"] = prov["exclusivity"]
        return exported

    async def _device_check(self, params: dict) -> dict:
        from inferyard.platforms.device_preflight import inspect_device

        model = Path(params["model_path"]) if params.get("model_path") else None
        return await asyncio.to_thread(
            inspect_device, self._model_scan_roots(params), model_path=model, disk_path=self.workspace
        )

    async def _assets_scan(self, params: JSONRecord) -> JSONRecord:
        from inferyard.platforms.asset_scan import scan_assets
        from inferyard.platforms.engine_scan_meta import merge_managed_engine_installations

        default_roots = self._engine_roots()
        engine_roots = (
            [Path(item) for item in params["engine_roots"]]
            if "engine_roots" in params
            else default_roots
        )
        include_meta = params.get("include_engine_meta") is True
        result = await asyncio.to_thread(
            scan_assets, self._model_scan_roots(params), engine_roots,
            include_engine_meta=include_meta, deletable_roots=default_roots,
        )
        merged = await asyncio.to_thread(
            merge_managed_engine_installations, result, engine_roots,
            include_engine_meta=include_meta, deletable_roots=default_roots,
        )
        if include_meta:
            annotate_scanned_assets(merged, self._workspaces())
        return merged

    def _upgrade_finished(self, task: asyncio.Future) -> None:
        if not task.cancelled() and task.exception() is None:
            self.restart_requested = True

    def _joined_uv(self) -> str | None:
        config = read_json_dict(self.state_dir / "agent_config.json")
        return config.get("uv_path") if config is not None else None

    def _require_idle(self) -> None:
        self._require_no_active_jobs()
        if any(r.get("status") in ("starting", "running", "stopping") for r in self.supervisor.list()):
            raise RPCError("run_active", "model service is running on this node")
        if any(d.get("finished_at") is None for d in self._download_manager().list()):
            raise RPCError("run_active", "download is active on this node")

    def _model_scan_roots(self, params: dict) -> list[Path]:
        if "models_roots" in params:
            return [Path(item) for item in params["models_roots"]]
        old = [p / "models" for p in self.previous_workspaces if (p / "models").is_dir()]
        return list(dict.fromkeys([*self.model_roots.paths(), *old]))

    def _asset_delete(self, params: JSONRecord) -> JSONRecord:
        return delete_node_asset(
            params,
            state_dir=self.state_dir,
            workspaces=self._workspaces(),
            supervisor=self.supervisor,
        )

    def _resolve_job_run_paths(self, report_id: str) -> list[str]:
        if record := self.jobs.jobs.get(report_id):
            details = (record.get("result") or {}).get("details") or {}
            if batch_runs := [str(p) for p in (details.get("runs") or []) if isinstance(p, str) and Path(p).is_dir()]:
                return batch_runs
            if isinstance(raw := (record.get("evidence_dir") or record.get("run_path")), str):
                raw_dir = Path(raw)
                if (raw_dir / "inputs.json").is_file() or (raw_dir / "manifest.json").is_file():
                    return [str(raw_dir)]
                if raw_dir.is_dir() and (nested := [str(p) for p in iter_job_run_dirs(raw_dir)]):
                    return nested
        results_dir = self.state_dir / "jobs" / report_id / "results"
        return [str(p) for p in iter_job_run_dirs(results_dir)] if results_dir.is_dir() else []

    @staticmethod
    def _find_uv() -> str | None:
        return find_uv()

    @classmethod
    def _install_managed_venv(cls, destination: Path, params: dict, *, progress_stream: bool) -> dict:
        return install_managed_venv(
            destination, params, progress_stream=progress_stream,
            upgrade=params.get("upgrade") is True, uv_finder=cls._find_uv,
        )

    @classmethod
    def _install_engine(cls, destination: Path, params: dict, *, progress_stream: bool) -> dict:
        from inferyard.application.preparation import execute_engine_prepare
        from inferyard.application.types import CommandRequest

        if _uses_managed_venv(params):
            return cls._install_managed_venv(destination, params, progress_stream=progress_stream)
        source = params.get("source_url") or params.get("source")
        if not isinstance(source, str) or not source:
            raise ValueError("engine source URL is required")
        destination.parent.mkdir(parents=True, exist_ok=True)
        code, result = execute_engine_prepare(CommandRequest(
            "engine prepare", engine_source_url=source, out=destination,
            expected_sha256=params.get("expected_sha256"),
            runtime_profile=params.get("runtime_profile"),
            runtime_source_url=params.get("runtime_source_url"),
            runtime_expected_sha256=params.get("runtime_expected_sha256"),
            runtime_sources=params.get("runtime_sources"),
            engine_timeout_seconds=float(params.get("timeout_seconds", 1800)),
            progress_stream=progress_stream, resume_transfer=params.get("resume") is True,
            proxy_origin=params.get("proxy_origin"),
        ))
        if code != 0:
            reason = ",".join(result.limitations) or "engine_install_failed"
            cause = result.details.get("failure_cause") if isinstance(result.details, dict) else None
            raise RPCError(cause or "engine_install_failed", reason)
        return asdict(result)

    def _managed_clean(self) -> JSONRecord:
        return managed_clean(self.state_dir, self.jobs)

    def _clean(self, params: JSONRecord) -> Mapping[str, JSONValue]:
        if not params.get("target"):
            return self._managed_clean()
        self._require_no_active_jobs()
        return clean_workspace_target(
            params,
            state_dir=self.state_dir,
            workspace=self.workspace,
            workspaces=self._workspaces(),
            supervisor=self.supervisor,
        )
