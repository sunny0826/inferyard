"""Control-plane RPC routing onto local node capabilities."""

from __future__ import annotations

import asyncio
import inspect
import os
import shutil
import time
from contextlib import suppress
from contextvars import ContextVar
from dataclasses import asdict
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard import __version__
from inferyard.contracts import node_protocol as protocol
from inferyard.node._common import SAFE_ID_CHARS, check_no_symlink_ancestors, read_json_dict
from inferyard.node.diagnostics import sanitize_text
from inferyard.node.engine_ops import (
    delete_managed_engine_dir, find_uv, is_engine_dir_in_use, managed_delete_unit,
)
from inferyard.node.engine_venv import install_managed_venv
from inferyard.node.model_roots import ModelRoots
from inferyard.node.report_export import (
    export_report, iter_job_run_dirs, list_reports, valid_report_id,
)
from inferyard.node.workspace_root import (
    MANAGED_SUBDIRS, default_workspace, load_workspaces, owning_workspace, save_workspace,
)

if TYPE_CHECKING:
    from inferyard.node.download_manager import NodeDownloadManager


class RPCError(RuntimeError):
    def __init__(self, code: str, message: str, details: dict | None = None):
        super().__init__(message)
        self.code, self.message, self.details = code, message, details

    def as_dict(self) -> dict:
        return {"code": self.code, "message": self.message, **({"details": self.details} if self.details else {})}


def _check_cleanup_tree(path: Path) -> None:
    if path.is_symlink():
        raise ValueError("workspace_cleanup_symlink_refused")
    if not path.exists() or not path.is_dir():
        return
    for root, directories, files in os.walk(path, followlinks=False):
        if any((Path(root) / name).is_symlink() for name in (*directories, *files)):
            raise ValueError("workspace_cleanup_symlink_refused")


def _remove_managed(path: Path) -> str | None:
    if not path.exists() and not path.is_symlink():
        return None
    shutil.rmtree(path) if path.is_dir() and not path.is_symlink() else path.unlink()
    return str(path)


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
    protocol.METHOD_NODE_CLI_UPGRADE, protocol.METHOD_NODE_DOWNLOAD_START,
    protocol.METHOD_JOB_START, protocol.METHOD_SERVICE_START, protocol.METHOD_NODE_ASSET_DELETE,
    protocol.METHOD_WORKSPACE_CLEAN, protocol.METHOD_NODE_WORKSPACE_SET,
})


class NodeRPC:
    def __init__(self, state_dir: Path, supervisor, jobs, downloads: NodeDownloadManager | None = None):
        self.state_dir = state_dir
        self.supervisor = supervisor
        self.jobs = jobs
        self.downloads = downloads
        self.model_roots = ModelRoots(state_dir, state_dir / "workspace")
        self._apply_workspace(*load_workspaces(state_dir))
        self.restart_requested = False
        self.upgrade_task: asyncio.Future | None = None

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

    async def _cli_upgrade(self, params: dict):
        from inferyard.node.cli_upgrade import upgrade_cli

        self._require_idle()
        task = asyncio.ensure_future(asyncio.to_thread(upgrade_cli, params, uv_path=self._joined_uv()))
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

    async def _call(self, method: str, params: dict):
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

    async def _assets_scan(self, params: dict) -> dict:
        from inferyard.platforms.asset_scan import scan_assets
        from inferyard.platforms.engine_scan_meta import merge_managed_engine_installations

        default_roots = self._engine_roots()
        engine_roots = [Path(item) for item in params.get("engine_roots", default_roots)]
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
            workspaces = [ws.resolve() for ws in self._workspaces()]
            for bucket in ("models", "engines"):
                for item in merged.get(bucket) or ():
                    raw_path = item.get("path") if isinstance(item, dict) else None
                    if not isinstance(raw_path, str) or not raw_path.strip():
                        continue
                    target = Path(raw_path)
                    try:
                        resolved = target.resolve()
                    except OSError:
                        resolved = target
                    owner = owning_workspace(resolved, workspaces)
                    if bucket == "models":
                        item["deletable"] = owner is not None
                    if owner is not None and (unit := managed_delete_unit(resolved, owner)) != resolved:
                        item["delete_path"] = str(unit)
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

    def _asset_delete(self, params: dict) -> dict:
        from inferyard.platforms.asset_cleanup import delete_asset_safely

        if "kind" in params and params["kind"] not in ("model", "engine"):
            raise ValueError("kind must be model or engine")
        raw = params["target"]
        if not isinstance(raw, str) or not raw.strip() or "\x00" in raw:
            raise ValueError("asset_delete_not_found")
        target = Path(raw)
        workspace = owning_workspace(target, self._workspaces())
        if workspace is None or ".." in target.parts:
            raise ValueError("asset_delete_outside_allowed_roots")
        check_no_symlink_ancestors(target, workspace, "asset_delete_symlink_refused")
        target = managed_delete_unit(target, workspace)
        if target.exists() and is_engine_dir_in_use(target, self.supervisor):
            raise RPCError("service_active", "asset is in use by an active service")
        if (managed_result := delete_managed_engine_dir(target, workspace)) is not None:
            return managed_result
        result = delete_asset_safely(
            target, allowed_roots=[workspace / name for name in MANAGED_SUBDIRS],
            protected_roots=[(self.state_dir / name).absolute() for name in ("jobs", "services")],
        )
        return {"deleted": True, "removed": result["deleted"]}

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

    def _managed_clean(self) -> dict:
        targets: list[Path] = []
        for record in self.jobs.list():
            state, job_id = record.get("state") or record.get("status"), record.get("job_id") or record.get("task_id")
            if state not in ("running", "starting") and isinstance(job_id, str):
                if not job_id or set(job_id) - SAFE_ID_CHARS:
                    raise ValueError("invalid job_id")
                targets.append(self.state_dir / "jobs" / job_id / "results")
        reports = self.state_dir / "reports"
        _check_cleanup_tree(reports)
        if reports.is_dir():
            targets.extend(reports.glob("export-*"))
        for name in ("candidates", "bound", "results", "reports"):
            root = default_workspace(self.state_dir) / name
            _check_cleanup_tree(root)
            if root.exists() and not root.is_dir():
                raise ValueError("workspace_cleanup_invalid_root")
            if root.is_dir():
                targets.extend(root.iterdir())
        unique = list(dict.fromkeys(targets))
        for target in unique:
            _check_cleanup_tree(target)
        return {"removed": [v for target in unique if (v := _remove_managed(target)) is not None]}

    def _clean(self, params: dict) -> dict:
        if not params.get("target"):
            return self._managed_clean()
        self._require_no_active_jobs()
        raw = params["target"]
        if not isinstance(raw, str) or not raw.strip() or "\x00" in raw:
            raise ValueError("asset_delete_not_found")
        target = Path(raw).absolute()
        check_targets = [target]
        if (workspace := owning_workspace(target, self._workspaces())) is not None and ".." not in target.parts:
            with suppress(OSError, ValueError):
                check_no_symlink_ancestors(target, workspace, "asset_delete_symlink_refused")
                if (unit := managed_delete_unit(target, workspace)) != target:
                    check_targets.append(unit)
        if any(not cand.is_symlink() and cand.exists() and is_engine_dir_in_use(cand, self.supervisor) for cand in check_targets):
            raise RPCError("service_active", "asset is in use by an active service")
        from inferyard.platforms.asset_cleanup import delete_asset_safely

        return delete_asset_safely(
            target,
            allowed_roots=[self.workspace / name for name in MANAGED_SUBDIRS],
            protected_roots=[self.state_dir / "jobs", self.state_dir / "services"],
        )
