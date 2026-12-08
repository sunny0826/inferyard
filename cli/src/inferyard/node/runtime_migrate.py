"""Trusted Go inferyardd runtime staging, probe spawn, autostart handoff, and rollback."""

from __future__ import annotations

import hashlib
import hmac
import os
import subprocess
import tempfile
import time
from collections.abc import Callable
from contextlib import suppress
from pathlib import Path
from typing import TYPE_CHECKING

import psutil

from inferyard._io import atomic_write_json, sync_directory
from inferyard.errors import PreflightError
from inferyard.node._common import check_no_symlink_ancestors, now_iso, read_json_dict
from inferyard.node.autostart import AutostartManager
from inferyard.node.credentials import ensure_python_executable
from inferyard.node.diagnostics import sanitize_text
from inferyard.node.rpc import RPCError
from inferyard.node.runtime_artifact import (
    FORBIDDEN_ARTIFACT_KEYS as FORBIDDEN_ARTIFACT_KEYS,
)
from inferyard.node.runtime_artifact import (
    RELEASE_BASE_URL as RELEASE_BASE_URL,
)
from inferyard.node.runtime_artifact import (
    SUPPORTED_TARGETS as SUPPORTED_TARGETS,
)
from inferyard.node.runtime_artifact import (
    TRUSTED_DOWNLOAD_HOSTS as TRUSTED_DOWNLOAD_HOSTS,
)
from inferyard.node.runtime_artifact import (
    fetch_trusted_bytes,
    normalize_target_version,
    official_asset_name,
    official_release_urls,
    parse_sha256sums,
    reject_forbidden_params,
    resolve_platform_target,
    validate_migration_id,
    validate_probe_timeout,
    validate_proxy,
    validate_trusted_download_url,
)
from inferyard.node.service_probe import terminate_tree
from inferyard.platforms.identity import process_start_ticks

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

MIGRATION_FILENAME = "migration.json"

type FetcherFn = Callable[[str, str | None], bytes]
type SpawnerFn = Callable[[list[str], Path], int]
type TerminatorFn = Callable[[int, int], str | None]
type TicksFn = Callable[[int], int]


def is_migration_committed(state_dir: Path, migration_id: str | None = None) -> bool:
    resolved = state_dir.expanduser().resolve()
    doc = read_json_dict(resolved / MIGRATION_FILENAME, allow_symlink=False)
    if doc is None or doc.get("state") != "committed":
        return False
    return migration_id is None or doc.get("migration_id") == migration_id


def _default_spawn(command: list[str], log_path: Path, cwd: Path) -> int:
    log_path.parent.mkdir(parents=True, exist_ok=True)
    with log_path.open("ab") as output:
        if os.name == "nt":
            flags = (
                getattr(subprocess, "CREATE_NEW_PROCESS_GROUP", 0x00000200)
                | getattr(subprocess, "DETACHED_PROCESS", 0x00000008)
            )
            proc = subprocess.Popen(
                command,
                cwd=str(cwd),
                stdin=subprocess.DEVNULL,
                stdout=output,
                stderr=subprocess.STDOUT,
                close_fds=True,
                creationflags=flags,
            )
        else:
            proc = subprocess.Popen(
                command,
                cwd=str(cwd),
                stdin=subprocess.DEVNULL,
                stdout=output,
                stderr=subprocess.STDOUT,
                close_fds=True,
                start_new_session=True,
            )
    return int(proc.pid)


def _reap_child(pid: int) -> None:
    if os.name == "nt":
        return
    with suppress(ChildProcessError, OSError):
        for _ in range(10):
            if os.waitpid(pid, os.WNOHANG)[0] != 0:
                return
            time.sleep(0.01)


def _default_terminate(pid: int, start_ticks: int) -> str | None:
    reason = terminate_tree(pid, start_ticks, graceful_timeout=2)
    _reap_child(pid)
    return reason


class RuntimeMigrator:
    def __init__(
        self,
        state_dir: Path,
        *,
        autostart: AutostartManager | None = None,
        fetcher: FetcherFn | None = None,
        spawner: SpawnerFn | None = None,
        terminator: TerminatorFn | None = None,
        ticks_fn: TicksFn | None = None,
    ) -> None:
        self.state_dir = state_dir.expanduser().resolve()
        self.autostart = autostart or AutostartManager(self.state_dir)
        self._fetcher = fetcher
        self._spawner = spawner
        self._terminator = terminator or _default_terminate
        self._ticks_fn = ticks_fn or process_start_ticks

    def _migration_path(self) -> Path:
        return self.state_dir / MIGRATION_FILENAME

    def _write_state(self, doc: JSONRecord) -> None:
        self.state_dir.mkdir(parents=True, exist_ok=True)
        path = self._migration_path()
        check_no_symlink_ancestors(path, self.state_dir, "migration_symlink_refused")
        atomic_write_json(path, doc, mode=0o600)

    def _read_state(self) -> JSONRecord | None:
        return read_json_dict(self._migration_path(), allow_symlink=False)

    def _fetch(self, url: str, proxy: str | None) -> bytes:
        validate_trusted_download_url(url)
        if self._fetcher is not None:
            return self._fetcher(url, proxy)
        return fetch_trusted_bytes(url, proxy=proxy)

    def _is_candidate_alive(self, pid: JSONValue, start_ticks: JSONValue) -> bool:
        if type(pid) is not int or pid <= 0 or type(start_ticks) is not int:
            return False
        try:
            if self._ticks_fn(pid) != start_ticks:
                return False
            if self._ticks_fn is process_start_ticks:
                proc = psutil.Process(pid)
                return proc.is_running() and proc.status() != psutil.STATUS_ZOMBIE
        except (OSError, PreflightError, psutil.Error):
            return False
        return True

    def _stage_verified_binary(
        self, version: str, target_os: str, target_arch: str, proxy: str | None
    ) -> Path:
        asset_name = official_asset_name(version, target_os, target_arch)
        checksums_url, binary_url = official_release_urls(version, asset_name)
        expected_sha = parse_sha256sums(self._fetch(checksums_url, proxy), asset_name)
        binary_bytes = self._fetch(binary_url, proxy)

        runtime_dir = self.state_dir / "runtime" / version
        runtime_dir.mkdir(parents=True, exist_ok=True)
        binary_name = "inferyardd.exe" if target_os == "windows" else "inferyardd"
        target_binary = runtime_dir / binary_name
        check_no_symlink_ancestors(target_binary, self.state_dir, "runtime_symlink_refused")

        fd, tmp_name = tempfile.mkstemp(dir=runtime_dir, prefix=".inferyardd-", suffix=".tmp")
        tmp_path = Path(tmp_name)
        try:
            with os.fdopen(fd, "wb") as stream:
                stream.write(binary_bytes)
                stream.flush()
                os.fsync(stream.fileno())
            actual_sha = hashlib.sha256(binary_bytes).hexdigest()
            if not hmac.compare_digest(actual_sha, expected_sha):
                tmp_path.unlink(missing_ok=True)
                raise RPCError("runtime_checksum_mismatch", f"SHA-256 mismatch for {asset_name}")
            if os.name != "nt":
                os.chmod(tmp_path, 0o700)
            os.replace(tmp_path, target_binary)
            if os.name != "nt":
                os.chmod(target_binary, 0o700)
            sync_directory(runtime_dir)
        finally:
            with suppress(OSError):
                tmp_path.unlink(missing_ok=True)
        return target_binary

    def _ensure_stage_allowed(self, migration_id: str) -> None:
        existing = self._read_state()
        if existing is None:
            return
        state = existing.get("state")
        if state == "committed":
            raise RPCError("migration_already_committed", "runtime migration is already committed")
        if (
            state in ("candidate_started", "autostart_switched")
            and existing.get("migration_id") != migration_id
            and self._is_candidate_alive(
                existing.get("candidate_pid"), existing.get("candidate_start_ticks")
            )
        ):
            raise RPCError("migration_in_progress", "another runtime migration is already active")

    def _spawn_candidate(
        self, staged_binary: Path, migration_id: str, probe_timeout: str, doc: JSONRecord
    ) -> tuple[int, int, Path]:
        log_path = self.state_dir / "runtime" / f"candidate-{migration_id}.log"
        command = [
            str(staged_binary),
            "node",
            "connect",
            "--state-dir",
            str(self.state_dir),
            "--migration-id",
            migration_id,
            "--probe-timeout",
            probe_timeout,
        ]
        try:
            pid = (
                self._spawner(command, log_path)
                if self._spawner is not None
                else _default_spawn(command, log_path, self.state_dir)
            )
            ticks = self._ticks_fn(pid)
        except (OSError, PreflightError, subprocess.SubprocessError) as exc:
            doc.update(state="rolled_back", reason="candidate_start_failed", updated_at=now_iso())
            self._write_state(doc)
            detail = sanitize_text(str(exc), limit=256, single_line=True) or type(exc).__name__
            raise RPCError("candidate_start_failed", detail) from exc
        return pid, ticks, log_path

    def stage_and_probe(
        self, params: JSONRecord, *, running_service_ids: list[str]
    ) -> JSONRecord:
        reject_forbidden_params(params)
        migration_id = validate_migration_id(params.get("migration_id"))
        target_version = normalize_target_version(params.get("target_version"))
        raw_proxy = params.get("proxy") if "proxy" in params else params.get("proxy_origin")
        proxy = validate_proxy(raw_proxy)
        probe_timeout = validate_probe_timeout(params.get("probe_timeout"))
        self._ensure_stage_allowed(migration_id)

        target_os, target_arch = resolve_platform_target()
        staged_binary = self._stage_verified_binary(target_version, target_os, target_arch, proxy)
        python_executable = ensure_python_executable(self.state_dir)
        autostart_snapshot = self.autostart.snapshot()
        doc: JSONRecord = {
            "migration_id": migration_id,
            "state": "staged",
            "target_version": target_version,
            "staged_binary": str(staged_binary),
            "state_dir": str(self.state_dir),
            "python_executable": python_executable,
            "autostart_snapshot": autostart_snapshot,
            "updated_at": now_iso(),
        }
        self._write_state(doc)
        pid, ticks, log_path = self._spawn_candidate(staged_binary, migration_id, probe_timeout, doc)
        doc.update(
            state="candidate_started",
            candidate_pid=pid,
            candidate_start_ticks=ticks,
            candidate_log=str(log_path),
            updated_at=now_iso(),
        )
        self._write_state(doc)
        return {
            "migration_id": migration_id,
            "state": "candidate_started",
            "target_version": target_version,
            "staged_binary": str(staged_binary),
            "candidate_pid": pid,
            "running_service_ids": list(running_service_ids),
        }

    def _rollback_failed_switch(
        self, doc: JSONRecord, snapshot: JSONRecord | None, *, activate: bool
    ) -> None:
        if snapshot is not None:
            with suppress(OSError, subprocess.SubprocessError, ValueError):
                self.autostart.restore(snapshot, activate=activate)
        pid, ticks = doc.get("candidate_pid"), doc.get("candidate_start_ticks")
        if type(pid) is int and type(ticks) is int:
            with suppress(OSError, ValueError, PreflightError, psutil.Error):
                self._terminator(pid, ticks)
        doc.update(state="rolled_back", reason="autostart_switch_failed", updated_at=now_iso())
        self._write_state(doc)

    def _require_candidate_started(self, migration_id: str) -> tuple[JSONRecord, str]:
        doc = self._read_state()
        if (
            doc is None
            or doc.get("migration_id") != migration_id
            or doc.get("state") != "candidate_started"
        ):
            raise RPCError("invalid_migration_state", "migration is not in candidate_started state")
        if not self._is_candidate_alive(doc.get("candidate_pid"), doc.get("candidate_start_ticks")):
            raise RPCError("candidate_not_alive", "migration candidate process is not alive")
        staged_binary = str(doc.get("staged_binary") or "")
        if not staged_binary:
            raise RPCError("invalid_migration_state", "staged_binary is missing from migration state")
        return doc, staged_binary

    def switch_autostart(self, params: JSONRecord) -> JSONRecord:
        reject_forbidden_params(params)
        migration_id = validate_migration_id(params.get("migration_id"))
        doc, staged_binary = self._require_candidate_started(migration_id)
        raw_snapshot = doc.get("autostart_snapshot")
        snapshot: JSONRecord | None = raw_snapshot if isinstance(raw_snapshot, dict) else None
        should_switch = (
            bool(snapshot and snapshot.get("installed")) or params.get("enable_autostart") is True
        )
        activate = params.get("activate", True) is not False

        if not should_switch:
            switched: JSONRecord = {"mode": "none", "installed": False}
        else:
            command = [staged_binary, "node", "connect", "--state-dir", str(self.state_dir)]
            try:
                switched = self.autostart.switch_command(command, activate=activate)
            except (OSError, subprocess.SubprocessError, ValueError, RuntimeError) as exc:
                self._rollback_failed_switch(doc, snapshot, activate=activate)
                detail = sanitize_text(str(exc), limit=512, single_line=True) or type(exc).__name__
                raise RPCError("autostart_switch_failed", detail) from exc

        doc.update(
            state="autostart_switched",
            autostart_switched=switched,
            autostart_activate=activate,
            updated_at=now_iso(),
        )
        self._write_state(doc)
        return {"migration_id": migration_id, "state": "autostart_switched", "autostart": switched}

    def rollback(self, params: JSONRecord) -> JSONRecord:
        reject_forbidden_params(params)
        migration_id = validate_migration_id(params.get("migration_id"))
        doc = self._read_state()
        if doc is None or doc.get("migration_id") != migration_id:
            raise RPCError("invalid_migration_state", "migration_id does not match active migration")
        if doc.get("state") == "committed":
            raise RPCError("migration_already_committed", "cannot roll back committed migration")

        activate = params.get("activate", True) is not False
        raw_snapshot = doc.get("autostart_snapshot")
        if doc.get("state") == "autostart_switched" and isinstance(raw_snapshot, dict):
            self.autostart.restore(raw_snapshot, activate=activate)
        pid, ticks = doc.get("candidate_pid"), doc.get("candidate_start_ticks")
        if type(pid) is int and type(ticks) is int and self._is_candidate_alive(pid, ticks):
            self._terminator(pid, ticks)

        doc["state"] = "rolled_back"
        reason = params.get("reason")
        if isinstance(reason, str) and reason.strip():
            doc["reason"] = sanitize_text(reason.strip(), limit=256, single_line=True)
        doc["updated_at"] = now_iso()
        self._write_state(doc)
        return {"migration_id": migration_id, "state": "rolled_back"}

    def dispatch(self, params: JSONRecord, *, running_service_ids: list[str]) -> JSONRecord:
        reject_forbidden_params(params)
        raw_action = params.get("action")
        action = "stage_and_probe" if raw_action is None else raw_action
        if action == "stage_and_probe":
            return self.stage_and_probe(params, running_service_ids=running_service_ids)
        if action == "switch_autostart":
            return self.switch_autostart(params)
        if action == "rollback":
            return self.rollback(params)
        raise RPCError("invalid_request", f"unsupported migration action: {action}")
