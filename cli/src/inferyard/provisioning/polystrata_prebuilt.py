"""Safe acquisition and extraction of prebuilt PolyStrata `strata-poly` binary archives."""

from __future__ import annotations

from dataclasses import dataclass
import json
import os
from pathlib import Path, PurePosixPath
import shutil
import struct
import tempfile

from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.acquire_errors import failure_details
from inferyard.provisioning.polystrata_archive import resolve_polystrata_source, stage_archive_file
from inferyard.provisioning.preparation_io import NewDirectory, PreparationError, linked
from inferyard.provisioning.runtime_archive import (
    extract_safe_tar,
    extract_safe_zip,
    strip_single_root,
)
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = ["DirectoryBackup", "PrebuiltPublish", "install_prebuilt_binary"]

_WINDOWS_ENGINE_BINARIES = frozenset({"strata-poly.exe", "strata.exe"})
_POSIX_ENGINE_BINARIES = frozenset({"strata-poly", "strata"})
_PREBUILT_EXEC_NAMES = frozenset(
    {*_WINDOWS_ENGINE_BINARIES, *_POSIX_ENGINE_BINARIES, "strata-vision", "strata-vision.exe"}
)
_MACHO_CPU = {"arm64": 0x0100000C, "x64": 0x01000007}
_ELF_MACHINE = {"x64": 62, "arm64": 183}
_PE_MACHINE = {"x64": 0x8664, "arm64": 0xAA64}


def _allowed_engine_binaries(system: str) -> frozenset[str]:
    return _WINDOWS_ENGINE_BINARIES if system == "Windows" else _POSIX_ENGINE_BINARIES


def _has_platform_engine_binary(paths, system: str) -> bool:
    allowed = _allowed_engine_binaries(system)
    return any(PurePosixPath(rel).parent == PurePosixPath(".") and rel.lower() in allowed for rel in paths)


def _is_compatible_binary(path: Path, system: str, arch: str) -> bool:
    try:
        with path.open("rb") as stream:
            data = stream.read(512)
            if system == "Darwin":
                want = _MACHO_CPU.get(arch)
                if len(data) < 8:
                    return False
                if data[:4] in (b"\xcf\xfa\xed\xfe", b"\xfe\xed\xfa\xcf"):
                    cpu = struct.unpack(("<" if data[0] == 0xCF else ">") + "I", data[4:8])[0]
                    return want is None or cpu == want
                if data[:4] in (b"\xca\xfe\xba\xbe", b"\xca\xfe\xba\xbf"):
                    stride = 20 if data[3] == 0xBE else 32
                    nfat = min(struct.unpack(">I", data[4:8])[0], 16)
                    if len(data) < 8 + nfat * stride:
                        return False
                    cpus = {struct.unpack(">I", data[8 + i * stride : 12 + i * stride])[0] for i in range(nfat)}
                    return want is None or want in cpus
                return False
            if system == "Linux":
                endian = "<" if len(data) >= 20 and data[5] == 1 else ">" if len(data) >= 20 and data[5] == 2 else ""
                if not endian or data[:4] != b"\x7fELF":
                    return False
                want = _ELF_MACHINE.get(arch)
                return want is None or struct.unpack(endian + "H", data[18:20])[0] == want
            if system == "Windows":
                if len(data) < 64 or data[:2] != b"MZ":
                    return False
                stream.seek(struct.unpack("<I", data[60:64])[0])
                pe_hdr = stream.read(6)
                if len(pe_hdr) < 6 or pe_hdr[:4] != b"PE\x00\x00":
                    return False
                want = _PE_MACHINE.get(arch)
                return want is None or struct.unpack("<H", pe_hdr[4:6])[0] == want
    except OSError:
        return False
    return True


def _raise_runtime_invalid() -> None:
    raise PreparationError(
        "polystrata_runtime_invalid", code=2,
        details=failure_details("setup_engine", "polystrata_runtime_invalid"),
    )


def _validate_extracted_binaries(extracted: Path, system: str, arch: str) -> None:
    allowed = _allowed_engine_binaries(system)
    candidates = [p for p in extracted.iterdir() if p.name.lower() in allowed and p.is_file() and not linked(p)]
    if not candidates or not any(_is_compatible_binary(p, system, arch) for p in candidates):
        _raise_runtime_invalid()


def _rollback_staged_dir(target_dir: Path, backup: Path, staging: Path, *, restore: bool) -> None:
    try:
        if os.path.lexists(target_dir):
            shutil.rmtree(target_dir, ignore_errors=True)
        if restore and os.path.lexists(backup) and not os.path.lexists(target_dir):
            os.rename(backup, target_dir)
            try:
                sync_directory(target_dir.parent)
            except OSError:
                pass
    finally:
        if not (restore and os.path.lexists(backup)):
            shutil.rmtree(staging, ignore_errors=True)


@dataclass
class _StagedBackup:
    target_dir: Path
    _staging: Path
    _backup: Path
    _restore: bool = True

    def commit(self) -> None:
        shutil.rmtree(self._staging, ignore_errors=True)

    def rollback(self) -> None:
        _rollback_staged_dir(self.target_dir, self._backup, self._staging, restore=self._restore)


@dataclass
class DirectoryBackup(_StagedBackup):
    @classmethod
    def stage(cls, target_dir: Path) -> DirectoryBackup | None:
        if not os.path.lexists(target_dir) or linked(target_dir) or not target_dir.is_dir():
            return None
        staging = Path(tempfile.mkdtemp(prefix=".polystrata-backup-", dir=target_dir.parent))
        backup = staging / target_dir.name
        try:
            os.rename(target_dir, backup)
        except OSError:
            shutil.rmtree(staging, ignore_errors=True)
            raise PreparationError("io_error", 4) from None
        obj = cls(target_dir, staging, backup, True)
        try:
            sync_directory(target_dir.parent)
        except OSError:
            obj.rollback()
            raise PreparationError("io_error", 4) from None
        return obj


@dataclass
class PrebuiltPublish(_StagedBackup):
    backend: str | None = None


def _extract_prebuilt(archive_path: Path, target: Path, *, kind: str, system: str) -> NewDirectory:
    def _validate(paths) -> None:
        if not _has_platform_engine_binary(paths, system):
            _raise_runtime_invalid()

    if kind == "tar_gz":
        return extract_safe_tar(
            archive_path, target, strip_prefix_fn=strip_single_root,
            validate_files=_validate, force_exec_names=_PREBUILT_EXEC_NAMES,
        )[0]
    return extract_safe_zip(
        archive_path, target, strip_prefix_fn=strip_single_root,
        validate_entries=_validate, force_exec_names=_PREBUILT_EXEC_NAMES,
    )[0]


def _read_build_json(extracted: Path) -> dict | None:
    build_json = extracted / "BUILD.json"
    if not build_json.is_file() or linked(build_json):
        return None
    try:
        meta = json.loads(build_json.read_text(encoding="utf-8"))
        return meta if isinstance(meta, dict) else None
    except (OSError, ValueError, UnicodeError):
        return None


def _infer_prebuilt_backend(
    extracted: Path, system: str, requested_backend: str | None, archive_name: str = ""
) -> str | None:
    if requested_backend in ("metal", "cuda", "hip"):
        return requested_backend
    if meta := _read_build_json(extracted):
        raw = str(meta.get("backend") or "").strip().lower()
        if raw in ("metal", "cuda", "hip"):
            return raw
        if raw == "rocm" or meta.get("hip") or meta.get("rocm"):
            return "hip"
        if meta.get("cuda"):
            return "cuda"
    lower_name = archive_name.lower()
    if "hip" in lower_name or "rocm" in lower_name:
        return "hip"
    if "cuda" in lower_name or (system == "Windows" and "strata-poly-windows" in lower_name):
        return "cuda"
    if system == "Darwin" or "macos" in lower_name:
        return "metal"
    return None


def _ensure_build_json_backend(extracted: Path, backend: str | None) -> None:
    if not backend:
        return
    meta = _read_build_json(extracted) or {}
    if not meta.get("backend"):
        meta["backend"] = backend
        (extracted / "BUILD.json").write_text(
            json.dumps(meta, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
        )


def install_prebuilt_binary(
    out_path: Path, *, prebuilt_source: str, expected_sha256: str | None, system: str,
    arch: str = "", requested_backend: str | None, timeout_seconds: float,
    proxy_origin: str | None, client, emitter: ProgressEmitter,
) -> PrebuiltPublish:
    """Download/copy, verify, extract, and atomically publish prebuilt strata-poly."""
    remote_src, local_archive, kind = resolve_polystrata_source(prebuilt_source)
    term_dir = out_path / "terminal"
    parent = term_dir if (term_dir.is_dir() and not linked(term_dir)) else out_path
    target_dir = parent / "engine-poly"
    if os.path.lexists(target_dir) and (linked(target_dir) or not target_dir.is_dir()):
        raise PreparationError("output_exists")

    staging = Path(tempfile.mkdtemp(prefix=".polystrata-prebuilt-", dir=parent))
    keep_staging = False
    try:
        archive_path, _, _ = stage_archive_file(
            staging, remote_source=remote_src, local_archive=local_archive,
            expected_sha256=expected_sha256, timeout_seconds=timeout_seconds,
            proxy_origin=proxy_origin, client=client, emitter=emitter,
            stage="setup_engine", step=3, step_total=4,
            download_detail="downloading prebuilt strata-poly",
            local_detail="extracting prebuilt strata-poly",
        )
        output = _extract_prebuilt(archive_path, staging / "extracted", kind=kind, system=system)
        _validate_extracted_binaries(output.path, system, arch)
        effective_backend = _infer_prebuilt_backend(
            output.path, system, requested_backend, archive_name=archive_path.name
        )
        _ensure_build_json_backend(output.path, effective_backend)
        sync_directory(output.path)

        backup = staging / "previous"
        had_prev = os.path.lexists(target_dir)
        if had_prev:
            os.rename(target_dir, backup)
        try:
            os.rename(output.path, target_dir)
        except OSError:
            if had_prev and os.path.lexists(backup) and not os.path.lexists(target_dir):
                try:
                    os.rename(backup, target_dir)
                except OSError:
                    keep_staging = True
            raise PreparationError("io_error", 4) from None
        pub = PrebuiltPublish(target_dir, staging, backup, had_prev, backend=effective_backend)
        keep_staging = True
        try:
            sync_directory(parent)
        except OSError:
            pub.rollback()
            raise PreparationError("io_error", 4) from None
        return pub
    finally:
        if not keep_staging:
            shutil.rmtree(staging, ignore_errors=True)
