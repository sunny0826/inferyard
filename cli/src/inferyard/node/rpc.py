"""Control-plane RPC routing onto local node capabilities."""

from __future__ import annotations

import asyncio
import os
import shutil
import time
from dataclasses import asdict
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard import __version__
from inferyard.contracts import node_protocol as protocol
from inferyard.node.model_roots import ModelRoots
from inferyard.node.report_export import export_report, list_reports

if TYPE_CHECKING:
    from inferyard.node.download_manager import NodeDownloadManager


class RPCError(RuntimeError):
    def __init__(self, code: str, message: str, details: dict | None = None):
        super().__init__(message)
        self.code = code
        self.message = message
        self.details = details

    def as_dict(self) -> dict:
        return {
            "code": self.code,
            "message": self.message,
            **({"details": self.details} if self.details else {}),
        }


def _check_cleanup_tree(path: Path) -> None:
    if path.is_symlink():
        raise ValueError("workspace_cleanup_symlink_refused")
    if not path.exists() or not path.is_dir():
        return
    for root, directories, files in os.walk(path, followlinks=False):
        for name in (*directories, *files):
            if (Path(root) / name).is_symlink():
                raise ValueError("workspace_cleanup_symlink_refused")


def _remove_managed(path: Path) -> str | None:
    if not path.exists() and not path.is_symlink():
        return None
    if path.is_dir() and not path.is_symlink():
        shutil.rmtree(path)
    else:
        path.unlink()
    return str(path)


def _engine_destination(workspace: Path, params: dict) -> Path:
    family, release = params["family"], params["release_id"]
    allowed = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"
    if not all(
        isinstance(value, str) and value and set(value) <= set(allowed)
        for value in (family, release)
    ):
        raise ValueError("invalid engine family or release_id")
    return workspace / "engines" / f"{family}-{release}"


def _uses_managed_venv(params: dict) -> bool:
    mode = str(params.get("install_mode") or "").strip()
    return mode == "managed_venv" or (
        not mode and bool(params.get("packages") or params.get("wheel_urls"))
    )


class NodeRPC:
    def __init__(
        self, state_dir: Path, supervisor, jobs, downloads: NodeDownloadManager | None = None
    ):
        self.state_dir = state_dir
        self.supervisor = supervisor
        self.jobs = jobs
        self.workspace = state_dir / "workspace"
        self.workspace.mkdir(parents=True, exist_ok=True)
        self.model_roots = ModelRoots(state_dir, self.workspace)
        self.downloads = downloads

    def _download_manager(self) -> NodeDownloadManager:
        if self.downloads is None:
            from inferyard.node.download_manager import NodeDownloadManager

            self.downloads = NodeDownloadManager(self.state_dir, self.workspace)
        return self.downloads

    async def call(self, method: str, params: dict):
        try:
            return await self._call(method, params)
        except RPCError:
            raise
        except (KeyError, TypeError, ValueError) as exc:
            raise RPCError("invalid_params", str(exc) or "invalid RPC parameters") from exc
        except (OSError, RuntimeError) as exc:
            raise RPCError("operation_failed", str(exc) or type(exc).__name__) from exc

    async def _call(self, method: str, params: dict):
        if method == protocol.METHOD_NODE_PING:
            return {
                "ok": True,
                "cli_version": __version__,
                "autostart_installed": (self.state_dir / "autostart.json").exists(),
                "ts": time.time(),
            }
        if method == protocol.METHOD_NODE_MODEL_ROOTS_GET:
            return self.model_roots.get()
        if method == protocol.METHOD_NODE_MODEL_ROOTS_SET:
            return self.model_roots.set(params)
        if method == protocol.METHOD_NODE_DOWNLOAD_START:
            return self._download_manager().start(params)
        if method == protocol.METHOD_NODE_DOWNLOAD_LIST:
            return {"downloads": self._download_manager().list()}
        if method == protocol.METHOD_NODE_DOWNLOAD_CANCEL:
            return await self._download_manager().cancel(params["task_id"])
        if method == protocol.METHOD_NODE_ASSET_DELETE:
            return await asyncio.to_thread(self._asset_delete, params)
        if method == protocol.METHOD_NODE_DEVICE_CHECK:
            return await self._device_check(params)
        if method == protocol.METHOD_NODE_ASSETS_SCAN:
            return await self._assets_scan(params)
        if method == protocol.METHOD_NODE_ENGINE_INSTALL:
            return await self._engine_install(params)
        if method == protocol.METHOD_SERVICE_LIST:
            return {"services": self.supervisor.list()}
        if method == protocol.METHOD_SERVICE_START:
            return await self.supervisor.start(params)
        if method == protocol.METHOD_SERVICE_STOP:
            if getattr(self.jobs, "has_active_jobs", lambda: False)():
                raise RPCError("run_active", "benchmark run is active on this node")
            return await self.supervisor.stop(
                params["service_id"], timeout=float(params.get("timeout_seconds", 5))
            )
        if method == protocol.METHOD_SERVICE_LOGS:
            return self.supervisor.logs(
                params["service_id"],
                limit=int(params.get("limit_bytes", 65536)),
                max_lines=int(params["max_lines"]) if params.get("max_lines") else None,
            )
        if method == protocol.METHOD_JOB_LIST:
            return {"jobs": self.jobs.list()}
        if method == protocol.METHOD_JOB_START:
            return await self.jobs.start_request(params)
        if method == protocol.METHOD_JOB_CANCEL:
            return await self.jobs.cancel(
                params["job_id"],
                force=params.get("force") is True,
                drain_timeout=float(params.get("drain_timeout_seconds", 30)),
            )
        if method == protocol.METHOD_JOB_PROGRESS:
            return self.jobs.progress(params["job_id"])
        if method == protocol.METHOD_REPORT_LIST:
            return {"reports": list_reports(self.state_dir / "reports")}
        if method == protocol.METHOD_REPORT_EXPORT:
            run_path = params.get("run_path")
            run_paths = params.get("run_paths")
            report_path = params.get("report_path")
            report_id = params.get("remote_report_id") or params.get("report_id")
            if not report_path and not run_path and not run_paths and isinstance(report_id, str):
                if "/" in report_id or "\\" in report_id or report_id in ("", ".", ".."):
                    raise RPCError("invalid_params", "invalid report_id")
                candidate_report = self.state_dir / "reports" / report_id
                if (candidate_report / "studio.json").is_file():
                    report_path = str(candidate_report)
                else:
                    resolved = self._resolve_job_run_paths(report_id)
                    if resolved:
                        run_paths = resolved
                    else:
                        report_path = str(candidate_report)
            return await asyncio.to_thread(
                export_report,
                state_dir=self.state_dir,
                run_path=run_path,
                run_paths=run_paths,
                report_path=report_path,
                out=params.get("out"),
            )
        if method == protocol.METHOD_WORKSPACE_CLEAN:
            return await asyncio.to_thread(self._clean, params)
        raise RPCError("method_not_found", method)

    async def _device_check(self, params: dict) -> dict:
        from inferyard.platforms.device_preflight import inspect_device

        roots = self._model_scan_roots(params)
        model = Path(params["model_path"]) if params.get("model_path") else None
        return await asyncio.to_thread(
            inspect_device,
            roots,
            model_path=model,
            disk_path=self.state_dir,
        )

    async def _assets_scan(self, params: dict) -> dict:
        from inferyard.node.model_roots import merge_managed_engine_installations
        from inferyard.platforms.asset_scan import scan_assets

        engine_roots = [Path(item) for item in params.get("engine_roots", [self.workspace / "engines"])]
        include_meta = params.get("include_engine_meta") is True
        deletable_roots = [self.workspace / "engines"]
        result = await asyncio.to_thread(
            scan_assets,
            self._model_scan_roots(params),
            engine_roots,
            include_engine_meta=include_meta,
            deletable_roots=deletable_roots,
        )
        return await asyncio.to_thread(
            merge_managed_engine_installations,
            result,
            engine_roots,
            include_engine_meta=include_meta,
            deletable_roots=deletable_roots,
        )

    def _model_scan_roots(self, params: dict) -> list[Path]:
        if "models_roots" in params:
            return [Path(item) for item in params["models_roots"]]
        return self.model_roots.paths()

    @staticmethod
    def _managed_delete_unit(target: Path, workspace: Path) -> Path:
        """Promote a file inside a managed download/install dir to its receipted unit root."""
        models_root = workspace / "models"
        if target.is_relative_to(models_root) and target != models_root:
            parent = target.parent
            if (
                parent != models_root
                and parent.is_relative_to(models_root)
                and (parent / "source.json").is_file()
                and not (parent / "source.json").is_symlink()
            ):
                return parent
        engines_root = workspace / "engines"
        if target.is_relative_to(engines_root) and target != engines_root:
            for candidate in (target, *target.parents):
                if candidate == engines_root or not candidate.is_relative_to(engines_root):
                    break
                if candidate.is_dir() and any(
                    (candidate / receipt).is_file() and not (candidate / receipt).is_symlink()
                    for receipt in ("engine-prepare.json", "runtime-receipt.json", "installation.json")
                ):
                    return candidate
        return target

    def _delete_managed_engine_dir(self, target: Path, workspace: Path) -> dict | None:
        """Delete a receipted engine dir while allowing venv or intra-dir shared-lib symlinks."""
        from inferyard.platforms.asset_cleanup import SEALED_EVIDENCE_MARKERS

        engines_root = (workspace / "engines").resolve()
        try:
            resolved = target.resolve(strict=True)
        except OSError:
            return None
        if resolved.parent != engines_root or not resolved.is_dir():
            return None
        def has_receipt(name: str) -> bool:
            p = resolved / name
            return p.is_file() and not p.is_symlink()
        venv_root = resolved / "venv"
        is_venv = has_receipt("installation.json") and venv_root.is_dir() and not venv_root.is_symlink()
        is_prepared = has_receipt("engine-prepare.json") or has_receipt("runtime-receipt.json")
        if not is_venv and not is_prepared:
            return None
        for root, directories, files in os.walk(resolved, followlinks=False):
            root_path = Path(root)
            in_venv = is_venv and (root_path == venv_root or root_path.is_relative_to(venv_root))
            for name in (*directories, *files):
                if name in SEALED_EVIDENCE_MARKERS:
                    raise ValueError("asset_delete_protected_evidence")
                entry = root_path / name
                if not entry.is_symlink():
                    continue
                if in_venv:
                    continue
                if is_prepared:
                    link_target = (entry.parent / os.readlink(entry)).resolve(strict=False)
                    if link_target.is_relative_to(resolved):
                        continue
                raise ValueError("asset_delete_symlink_refused")
        shutil.rmtree(resolved)
        return {"deleted": True, "removed": str(resolved)}

    def _asset_delete(self, params: dict) -> dict:
        from inferyard.platforms.asset_cleanup import delete_asset_safely
        from inferyard.provisioning.preparation_io import linked

        if "kind" in params and params["kind"] not in ("model", "engine"):
            raise ValueError("kind must be model or engine")
        raw = params["target"]
        if not isinstance(raw, str) or not raw.strip() or "\x00" in raw:
            raise ValueError("asset_delete_not_found")
        target = Path(raw)
        workspace = self.workspace.absolute()
        if linked(workspace):
            raise ValueError("asset_delete_symlink_refused")
        if not target.is_relative_to(workspace):
            workspace = workspace.resolve()
        if not target.is_relative_to(workspace) or ".." in target.parts:
            raise ValueError("asset_delete_outside_allowed_roots")
        for parent in target.parents:
            if not parent.is_relative_to(workspace):
                break
            if os.path.lexists(parent) and linked(parent):
                raise ValueError("asset_delete_symlink_refused")
        if os.path.lexists(target) and linked(target):
            raise ValueError("asset_delete_symlink_refused")
        target = self._managed_delete_unit(target, workspace)
        if (managed_result := self._delete_managed_engine_dir(target, workspace)) is not None:
            return managed_result
        result = delete_asset_safely(
            target,
            allowed_roots=[self.workspace.absolute()],
            protected_roots=[(self.state_dir / name).absolute() for name in ("jobs", "services")],
        )
        return {"deleted": True, "removed": result["deleted"]}

    def _resolve_job_run_paths(self, report_id: str) -> list[str]:
        record = self.jobs.jobs.get(report_id)
        if record:
            details = (record.get("result") or {}).get("details") or {}
            batch_runs = [
                str(p) for p in (details.get("runs") or []) if isinstance(p, str) and Path(p).is_dir()
            ]
            if batch_runs:
                return batch_runs
            raw = record.get("evidence_dir") or record.get("run_path")
            if isinstance(raw, str):
                raw_dir = Path(raw)
                if (raw_dir / "inputs.json").is_file() or (raw_dir / "manifest.json").is_file():
                    return [str(raw_dir)]
                if raw_dir.is_dir():
                    nested = [str(m.parent) for m in sorted(raw_dir.rglob("inputs.json"))]
                    if nested:
                        return nested
        results_dir = self.state_dir / "jobs" / report_id / "results"
        if results_dir.is_dir():
            return [str(m.parent) for m in sorted(results_dir.rglob("inputs.json"))]
        return []

    @staticmethod
    def _find_uv() -> str | None:
        exe = "uv.exe" if os.name == "nt" else "uv"
        uv_dir = os.environ.get("INFERYARD_UV_DIR")
        candidates = [
            Path(uv_dir) / exe if uv_dir else None,
            Path.home() / ".local" / "share" / "inferyard" / "bin" / exe,
            Path.home() / ".local" / "bin" / exe,
        ]
        for candidate in candidates:
            if candidate is not None and candidate.is_file() and os.access(candidate, os.X_OK):
                return str(candidate)
        return shutil.which("uv")

    @classmethod
    def _install_managed_venv(
        cls, destination: Path, params: dict, *, progress_stream: bool
    ) -> dict:
        import subprocess
        from inferyard.application.engine_detect import execute as init_execute
        from inferyard.application.types import CommandRequest
        from inferyard.provisioning.transfer_progress import ProgressEmitter

        uv = cls._find_uv()
        if not uv:
            raise RPCError("engine_install_failed", "uv_not_found")
        destination.mkdir(parents=True, exist_ok=True)
        venv_dir = destination / "venv"
        py_ver = str(params.get("python") or "3.12")
        env = os.environ.copy()
        proxy = params.get("proxy_origin")
        if isinstance(proxy, str) and proxy:
            env["HTTPS_PROXY"] = env["HTTP_PROXY"] = proxy
        emitter = ProgressEmitter(enabled=progress_stream)
        run_options = (
            {"stdout": subprocess.DEVNULL, "stderr": subprocess.DEVNULL}
            if progress_stream else {}
        )
        emitter.update("preparing", 0)
        subprocess.run(
            [uv, "venv", "--python", py_ver, str(venv_dir)], check=True, env=env, **run_options
        )
        venv_py = venv_dir / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")
        wheels = [str(w) for w in (params.get("wheel_urls") or []) if w]
        pkgs = [str(p) for p in (params.get("packages") or []) if p]
        if not wheels and not pkgs:
            raise ValueError("managed_venv requires wheel_urls or packages")
        emitter.update("downloading", 0)
        subprocess.run(
            [uv, "pip", "install", "--python", str(venv_py), *wheels, *pkgs],
            check=True,
            env=env,
            **run_options,
        )
        emitter.update("preparing", 0)
        inst_path = destination / "installation.json"
        code, result = init_execute(
            CommandRequest(
                "engine init-installation",
                family=str(params.get("family") or ""),
                executable=venv_py,
                working_directory=destination,
                runtime_roots=[venv_dir],
                out=inst_path,
            )
        )
        if code != 0:
            raise RPCError("engine_install_failed", ",".join(result.limitations))
        return {"installation_path": str(inst_path), "install_mode": "managed_venv", "status": "done"}

    async def _engine_install(self, params: dict) -> dict:
        out = params.get("out")
        destination = Path(out) if out else _engine_destination(self.workspace, params)
        return await asyncio.to_thread(self._install_engine, destination, params)

    @classmethod
    def _install_engine(
        cls, destination: Path, params: dict, *, progress_stream: bool = False
    ) -> dict:
        from inferyard.application.engine_prepare import execute
        from inferyard.application.types import CommandRequest

        if _uses_managed_venv(params):
            return cls._install_managed_venv(destination, params, progress_stream=progress_stream)
        source = params.get("source_url") or params.get("source")
        if not isinstance(source, str) or not source:
            raise ValueError("engine source URL is required")
        destination.parent.mkdir(parents=True, exist_ok=True)
        request = CommandRequest(
            "engine prepare",
            engine_source_url=source,
            out=destination,
            expected_sha256=params.get("expected_sha256"),
            runtime_profile=params.get("runtime_profile"),
            runtime_source_url=params.get("runtime_source_url"),
            runtime_expected_sha256=params.get("runtime_expected_sha256"),
            engine_timeout_seconds=float(params.get("timeout_seconds", 1800)),
            progress_stream=progress_stream,
            resume_transfer=params.get("resume") is True,
            proxy_origin=params.get("proxy_origin"),
        )
        code, result = execute(request)
        if code != 0:
            raise RPCError("engine_install_failed", ",".join(result.limitations))
        return asdict(result)

    def _managed_clean(self) -> dict:
        targets = []
        for record in self.jobs.list():
            state = record.get("state") or record.get("status")
            job_id = record.get("job_id") or record.get("task_id")
            if state not in ("running", "starting") and isinstance(job_id, str):
                if not job_id or set(job_id) - set("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"):
                    raise ValueError("invalid job_id")
                targets.append(self.state_dir / "jobs" / job_id / "results")
        reports = self.state_dir / "reports"
        _check_cleanup_tree(reports)
        if reports.is_dir():
            targets.extend(path for path in reports.glob("export-*"))
        for name in ("candidates", "bound", "results", "reports"):
            root = self.workspace / name
            _check_cleanup_tree(root)
            if root.exists() and not root.is_dir():
                raise ValueError("workspace_cleanup_invalid_root")
            if root.is_dir():
                targets.extend(root.iterdir())
        targets = list(dict.fromkeys(targets))
        for target in targets:
            _check_cleanup_tree(target)
        removed = [value for target in targets if (value := _remove_managed(target)) is not None]
        return {"removed": removed}

    def _clean(self, params: dict) -> dict:
        if not params.get("target"):
            return self._managed_clean()
        from inferyard.platforms.asset_cleanup import delete_asset_safely

        target = Path(params["target"]).absolute()
        return delete_asset_safely(
            target,
            allowed_roots=[self.workspace],
            protected_roots=[self.state_dir / "jobs", self.state_dir / "services"],
        )
