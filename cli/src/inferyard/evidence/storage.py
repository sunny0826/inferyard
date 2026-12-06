"""Append-only evidence, atomic snapshots, and strict offline reads."""

from __future__ import annotations

import hashlib
import os
import time
import uuid
from datetime import UTC, datetime
from pathlib import Path, PureWindowsPath

from inferyard import SCHEMA_VERSION
from inferyard.contracts.json_digest import is_nonneg_int
from inferyard.contracts.redaction import Redactor
from inferyard.contracts.validation import json_bytes, strict_json_loads, validate_document
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.platforms.platform_io import filesystem_path, open_nofollow, publish, resolved_within, sync_directory

_CORE_OBS_LOGS = frozenset({"environment.jsonl", "schedule.jsonl"})
_LAZY_OBS_LOGS = frozenset({"external-cpu.jsonl", "request-environment.jsonl", "safety-checks.jsonl"})
_OBS_DECLARATIONS = {"collector": "collector.json", "observer": "observer.json", "boundary_observer": "boundary-observer.json"}


def sha256_file(path: Path) -> str:
    with filesystem_path(path).open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def fsync_directory(path: Path) -> None:
    sync_directory(path)


def atomic_bytes(path: Path, content: bytes, *, overwrite=False) -> None:
    """Publish fully synced bytes. link() provides no-overwrite atomic publication."""
    path = filesystem_path(path)
    tmp = path.parent / f".{uuid.uuid4().hex}.tmp"
    try:
        with os.fdopen(open_nofollow(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL), "wb") as stream:
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
        publish(tmp, path, overwrite)
        fsync_directory(path.parent)
    except OSError as exc:
        raise EvidenceError("atomic_write_failed") from exc
    finally:
        tmp.unlink(missing_ok=True)


def local_file(root: Path, relative: str) -> Path:
    name = Path(relative)
    if name.is_absolute() or PureWindowsPath(relative).drive or (os.name == "nt" and ":" in relative) or ".." in name.parts or not name.parts:
        raise EvidenceError("unsafe_evidence_path")
    candidate = root / name
    if not resolved_within(candidate, root):
        raise EvidenceError("unsafe_evidence_symlink")
    return filesystem_path(candidate)


def new_output(out: Path, inputs: list[Path]) -> None:
    """Create a new output directory that never contains original evidence inputs."""
    resolved = out.resolve()
    if any(resolved.is_relative_to(p.resolve()) for p in inputs):
        raise EvidenceError("report_output_inside_original_evidence")
    out.parent.mkdir(parents=True, exist_ok=True)
    out.mkdir(mode=0o700)


def read_json(path: Path):
    try:
        return strict_json_loads(filesystem_path(path).read_bytes().decode("utf-8"))
    except (OSError, UnicodeError, ContractError) as exc:
        raise EvidenceError("invalid_json_evidence") from exc


def read_jsonl(path: Path) -> tuple[list[dict], list[str]]:
    records, limitations, offset = [], [], 0
    try:
        with filesystem_path(path).open("rb") as stream:
            for line in stream:
                if not line.endswith(b"\n"):
                    limitations.append(f"truncated_tail_at_byte:{offset}")
                    break
                rec = strict_json_loads(line.decode("utf-8"))
                if not isinstance(rec, dict):
                    raise EvidenceError("invalid_jsonl_record")
                records.append(rec)
                offset += len(line)
    except (OSError, UnicodeError, ContractError) as exc:
        raise EvidenceError("corrupt_jsonl_evidence") from exc
    return records, limitations


class EvidenceStore:
    def __init__(self, root: Path, redactor: Redactor | None = None, *, run_id: str | None = None):
        self._initialize(root, redactor, run_id=run_id)
        try:
            self._open_logs(("events.jsonl", "memory.jsonl", "environment.jsonl", "schedule.jsonl"))
        except BaseException:
            self.close()
            raise

    def _initialize(self, root, redactor=None, *, run_id=None):
        self.redactor = redactor or Redactor()
        self.run_id = run_id or datetime.now(UTC).strftime("%Y%m%dT%H%M%SZ-") + uuid.uuid4().hex
        if Path(self.run_id).name != self.run_id or self.run_id in ("", ".", ".."):
            raise EvidenceError("invalid_run_id")
        filesystem_path(root).mkdir(parents=True, exist_ok=True)
        self.path = root / self.run_id
        filesystem_path(self.path).mkdir(mode=0o700)
        fsync_directory(root)
        self.clock_id = "clock-" + uuid.uuid4().hex
        self._seq = {"events.jsonl": 0, "memory.jsonl": 0}
        self._logs, self._pending_sync, self._last_flush = {}, set(), time.monotonic()
        self.sealed, self._write_error = False, None

    def _ensure_writable(self):
        if self.sealed:
            raise EvidenceError("sealed_run")
        if self._write_error is not None:
            raise self._write_error

    def _open_logs(self, filenames):
        self._ensure_writable()
        try:
            for fn in filenames:
                self._logs[fn] = os.fdopen(open_nofollow(self.path / fn, os.O_WRONLY | os.O_CREAT | os.O_EXCL), "wb")
                self._pending_sync.add(fn)
            fsync_directory(self.path)
        except OSError as exc:
            self._write_error = EvidenceError("evidence_append_failed")
            raise self._write_error from exc

    def snapshot(self, name: str, value) -> None:
        self._ensure_writable()
        atomic_bytes(local_file(self.path, name), json_bytes(self.redactor.clean(value) if self.redactor.secrets else value))

    def text_snapshot(self, name: str, value: str) -> None:
        self._ensure_writable()
        atomic_bytes(local_file(self.path, name), self.redactor.text(value).encode("utf-8"))

    def observe(self, kind, payload, *, stage, key=None):
        if kind not in _OBS_DECLARATIONS or stage != "prepare" or key is not None:
            raise EvidenceError("invalid_observation_record")
        self.snapshot(_OBS_DECLARATIONS[kind], payload)

    def _append(self, name: str, value, *, sync=False):
        self._ensure_writable()
        try:
            content = json_bytes(self.redactor.clean(value) if self.redactor.secrets else value)
        except ValueError as exc:
            self._write_error = EvidenceError("evidence_append_failed")
            raise self._write_error from exc
        self._append_encoded(name, content, sync=sync)

    def _append_encoded(self, name, content, *, sync=False):
        self._ensure_writable()
        try:
            if self._logs[name].write(content) != len(content):
                raise OSError("short evidence append")
            self._pending_sync.add(name)
            self.flush(sync=True) if sync else self.flush_due()
        except (OSError, ValueError) as exc:
            self._write_error = EvidenceError("evidence_append_failed")
            raise self._write_error from exc

    def observation(self, name: str, value: dict):
        if name in _LAZY_OBS_LOGS:
            self._ensure_writable()
            if name not in self._logs:
                self._open_logs((name,))
            self._append(name, value)
        elif name in _CORE_OBS_LOGS:
            self._append(name, value)
        else:
            raise EvidenceError("invalid_observation_log")

    def append_sample(self, sample: dict, *, experiment_id: str, trial_id: str) -> dict:
        seq = self._seq["memory.jsonl"] + 1
        value = {
            **sample, "schema_version": SCHEMA_VERSION, "run_id": self.run_id,
            "experiment_id": experiment_id, "trial_id": trial_id,
            "seq": seq, "clock_id": self.clock_id, "utc": datetime.now(UTC).isoformat(),
        }
        validate_document("sample", value)
        self._append("memory.jsonl", value)
        self._seq["memory.jsonl"] = seq
        return value

    def flush_due(self):
        if time.monotonic() - self._last_flush >= 0.5:
            self.flush(sync=True)

    def flush(self, *, sync=False):
        self._ensure_writable()
        try:
            for name, stream in self._logs.items():
                if name in self._pending_sync and not stream.closed:
                    stream.flush()
                    if sync:
                        os.fsync(stream.fileno())
                        self._pending_sync.remove(name)
            self._last_flush = time.monotonic()
        except (OSError, ValueError) as exc:
            self._write_error = EvidenceError("evidence_flush_failed")
            raise self._write_error from exc

    def seal(self, extra: dict | None = None):
        self.flush(sync=True)
        files = {
            p.name: {"sha256": sha256_file(p), "bytes": p.stat().st_size, "derived": p.name in ("summary.json", "report.html", "requests.jsonl")}
            for p in sorted(filesystem_path(self.path).iterdir())
            if p.is_file() and p.name != "manifest.json" and not p.name.startswith(".")
        }
        manifest = {"schema_version": SCHEMA_VERSION, "run_id": self.run_id, "sealed": True, "files": files, **(extra or {})}
        validate_document("manifest", manifest)
        self.snapshot("manifest.json", manifest)
        self.sealed = True

    def close(self):
        failed = self._write_error is not None
        try:
            if not failed and not self.sealed:
                self.flush(sync=True)
        finally:
            first_error = None
            for stream in self._logs.values():
                try:
                    stream.close()
                except (OSError, ValueError) as exc:
                    first_error = first_error or exc
            if first_error is not None and not failed:
                self._write_error = EvidenceError("evidence_flush_failed")
                raise self._write_error from first_error


def verify_manifest_files(root: Path, manifest, *, observed=None) -> list[str]:
    """Check physical originals before interpreting an unsupported declaration."""
    limitations = []
    if not isinstance(manifest, dict) or manifest.get("sealed") is not True or not isinstance(manifest.get("files"), dict):
        raise EvidenceError("invalid_manifest")
    for name, info in manifest["files"].items():
        if name == "manifest.json" or not isinstance(info, dict) or not is_nonneg_int(info.get("bytes")):
            raise EvidenceError("invalid_manifest_entry")
        path = local_file(root, name)
        valid = (
            observed[name] == (info.get("bytes"), info.get("sha256"))
            if observed is not None and name in observed
            else path.is_file() and path.stat().st_size == info.get("bytes") and sha256_file(path) == info.get("sha256")
        )
        if not valid:
            if name in ("summary.json", "report.html"):
                limitations.append(f"derived_evidence_damaged:{name}")
            else:
                raise EvidenceError("original_evidence_hash_mismatch")
    return limitations


def verify_manifest(root: Path, *, _manifest=None, _observed=None) -> list[str]:
    manifest_path = local_file(root, "manifest.json")
    if not manifest_path.exists():
        return ["manifest_missing_unsealed_run"]
    manifest = read_json(manifest_path) if _manifest is None else _manifest
    limitations = verify_manifest_files(root, manifest, observed=_observed)
    from inferyard.evidence.formats import require_core

    require_core(manifest, "manifest")
    try:
        validate_document("manifest", manifest)
    except ContractError as exc:
        raise EvidenceError("invalid_manifest") from exc
    if "requests.jsonl" in manifest["files"]:
        raise UnsupportedFormat("run.source", "requests.jsonl", ("events.jsonl",))
    return limitations
