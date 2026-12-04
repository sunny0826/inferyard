"""Append-only evidence, atomic snapshots, and strict offline reads."""

from __future__ import annotations

import hashlib
import os
import time
import uuid
from datetime import UTC, datetime
from pathlib import Path, PureWindowsPath

from inferyard import SCHEMA_VERSION
from inferyard.contracts.redaction import Redactor
from inferyard.contracts.validation import json_bytes, strict_json_loads, validate_document
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.platforms.platform_io import (
    filesystem_path,
    open_nofollow,
    publish,
    resolved_within,
    sync_directory,
)


def sha256_file(path: Path) -> str:
    with filesystem_path(path).open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def fsync_directory(path: Path) -> None:
    sync_directory(path)


def atomic_bytes(path: Path, content: bytes, *, overwrite=False) -> None:
    """Publish fully synced bytes. link() provides no-overwrite atomic publication."""
    path = filesystem_path(path)
    temporary = path.parent / f".{uuid.uuid4().hex}.tmp"
    try:
        fd = open_nofollow(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL)
        with os.fdopen(fd, "wb") as stream:
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
        publish(temporary, path, overwrite)
        fsync_directory(path.parent)
    except OSError as exc:
        raise EvidenceError("atomic_write_failed") from exc
    finally:
        temporary.unlink(missing_ok=True)


def local_file(root: Path, relative: str) -> Path:
    name = Path(relative)
    if (
        name.is_absolute()
        or PureWindowsPath(relative).drive
        or (os.name == "nt" and ":" in relative)
        or ".." in name.parts
        or not name.parts
    ):
        raise EvidenceError("unsafe_evidence_path")
    candidate = root / name
    if not resolved_within(candidate, root):
        raise EvidenceError("unsafe_evidence_symlink")
    return filesystem_path(candidate)


def new_output(out: Path, inputs: list[Path]) -> None:
    """Create a new output directory that never contains original evidence inputs."""
    resolved = out.resolve()
    if any(resolved.is_relative_to(path.resolve()) for path in inputs):
        raise EvidenceError("report_output_inside_original_evidence")
    out.parent.mkdir(parents=True, exist_ok=True)
    out.mkdir(mode=0o700)


def read_json(path: Path):
    try:
        with filesystem_path(path).open("rb") as stream:
            raw = stream.read()
        return strict_json_loads(raw.decode("utf-8"))
    except (OSError, UnicodeError, ContractError) as exc:
        raise EvidenceError("invalid_json_evidence") from exc


def read_jsonl(path: Path) -> tuple[list[dict], list[str]]:
    records, limitations = [], []
    try:
        with filesystem_path(path).open("rb") as stream:
            offset = 0
            for line in stream:
                if not line.endswith(b"\n"):
                    limitations.append(f"truncated_tail_at_byte:{offset}")
                    break
                record = strict_json_loads(line.decode("utf-8"))
                if not isinstance(record, dict):
                    raise EvidenceError("invalid_jsonl_record")
                records.append(record)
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
        self._logs = {}
        self._pending_sync = set()
        self._last_flush = time.monotonic()
        self.sealed = False
        self._write_error = None

    def _ensure_writable(self):
        if self.sealed:
            raise EvidenceError("sealed_run")
        if self._write_error is not None:
            raise self._write_error

    def _open_logs(self, filenames):
        self._ensure_writable()
        try:
            for filename in filenames:
                fd = open_nofollow(self.path / filename, os.O_WRONLY | os.O_CREAT | os.O_EXCL)
                self._logs[filename] = os.fdopen(fd, "wb")
                self._pending_sync.add(filename)
            fsync_directory(self.path)
        except OSError as exc:
            self._write_error = EvidenceError("evidence_append_failed")
            raise self._write_error from exc

    def snapshot(self, name: str, value) -> None:
        self._ensure_writable()
        cleaned = self.redactor.clean(value) if self.redactor.secrets else value
        atomic_bytes(local_file(self.path, name), json_bytes(cleaned))

    def text_snapshot(self, name: str, value: str) -> None:
        self._ensure_writable()
        atomic_bytes(local_file(self.path, name), self.redactor.text(value).encode("utf-8"))

    def observe(self, kind, payload, *, stage, key=None):
        declarations = {
            "collector": "collector.json",
            "observer": "observer.json",
            "boundary_observer": "boundary-observer.json",
        }
        if kind not in declarations or stage != "prepare" or key is not None:
            raise EvidenceError("invalid_observation_record")
        self.snapshot(declarations[kind], payload)

    def _append(self, name: str, value, *, sync=False):
        self._ensure_writable()
        try:
            cleaned = self.redactor.clean(value) if self.redactor.secrets else value
            content = json_bytes(cleaned)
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
            if sync:
                self.flush(sync=True)
            else:
                self.flush_due()
        except (OSError, ValueError) as exc:
            self._write_error = EvidenceError("evidence_append_failed")
            raise self._write_error from exc

    def observation(self, name: str, value: dict):
        if name not in ("environment.jsonl", "schedule.jsonl"):
            raise EvidenceError("invalid_observation_log")
        self._append(name, value)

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
        files = {}
        for path in sorted(filesystem_path(self.path).iterdir()):
            if path.is_file() and path.name != "manifest.json" and not path.name.startswith("."):
                files[path.name] = {
                    "sha256": sha256_file(path),
                    "bytes": path.stat().st_size,
                    "derived": path.name in ("summary.json", "report.html", "requests.jsonl"),
                }
        manifest = {
            "schema_version": SCHEMA_VERSION,
            "run_id": self.run_id,
            "sealed": True,
            "files": files,
            **(extra or {}),
        }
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
    if (
        not isinstance(manifest, dict)
        or manifest.get("sealed") is not True
        or not isinstance(manifest.get("files"), dict)
    ):
        raise EvidenceError("invalid_manifest")
    for name, info in manifest["files"].items():
        if name == "manifest.json" or not isinstance(info, dict):
            raise EvidenceError("invalid_manifest_entry")
        if type(info.get("bytes")) is not int or info["bytes"] < 0:
            raise EvidenceError("invalid_manifest_entry")
        path = local_file(root, name)
        if observed is not None and name in observed:
            size, digest = observed[name]
            valid = size == info.get("bytes") and digest == info.get("sha256")
        else:
            valid = path.is_file() and path.stat().st_size == info.get("bytes")
            valid = valid and sha256_file(path) == info.get("sha256")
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
    manifest = _manifest if _manifest is not None else read_json(manifest_path)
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
