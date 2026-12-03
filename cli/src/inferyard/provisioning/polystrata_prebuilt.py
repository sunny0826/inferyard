"""Safe acquisition and extraction of prebuilt PolyStrata `strata-poly` binary archives."""

from __future__ import annotations

from dataclasses import dataclass
import json
import os
from pathlib import Path, PurePosixPath
import shutil
import struct
import tarfile
import tempfile
import zipfile

from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.acquire_errors import failure_details
from inferyard.provisioning.engine_source_download import download_to_stream, run_with_client
from inferyard.provisioning.polystrata_archive import _copy_and_sha256, resolve_polystrata_source
from inferyard.provisioning.preparation_io import NewDirectory, PreparationError, linked
from inferyard.provisioning.runtime_archive import (
    TAR_ERRORS,
    normalize_tar_name,
    resolve_virtual_symlinks,
    validate_tar_link,
    zip_entries,
)
from inferyard.provisioning.transfer_progress import ProgressEmitter

__all__ = ["DirectoryBackup", "PrebuiltPublish", "install_prebuilt_binary"]

_WINDOWS_ENGINE_BINARIES = frozenset({"strata-poly.exe", "strata.exe"})
_POSIX_ENGINE_BINARIES = frozenset({"strata-poly", "strata"})
_PREBUILT_EXEC_NAMES = frozenset(
    {*_WINDOWS_ENGINE_BINARIES, *_POSIX_ENGINE_BINARIES, "strata-vision", "strata-vision.exe"}
)


def _allowed_engine_binaries(system: str) -> frozenset[str]:
    return _WINDOWS_ENGINE_BINARIES if system == "Windows" else _POSIX_ENGINE_BINARIES


def _has_platform_engine_binary(paths, system: str) -> bool:
    allowed = _allowed_engine_binaries(system)
    return any(
        PurePosixPath(rel).parent == PurePosixPath(".") and rel.lower() in allowed
        for rel in paths
    )


def _is_compatible_binary(path: Path, system: str, arch: str) -> bool:
    try:
        with path.open("rb") as stream:
            data = stream.read(512)
            if system == "Darwin":
                want_cpu = 0x0100000C if arch == "arm64" else 0x01000007 if arch == "x64" else None
                if len(data) < 8:
                    return False
                if data[:4] in (b"\xcf\xfa\xed\xfe", b"\xfe\xed\xfa\xcf"):
                    endian = "<" if data[0] == 0xCF else ">"
                    cpu = struct.unpack(endian + "I", data[4:8])[0]
                    return want_cpu is None or cpu == want_cpu
                if data[:4] in (b"\xca\xfe\xba\xbe", b"\xca\xfe\xba\xbf"):
                    stride = 20 if data[3] == 0xBE else 32
                    nfat = min(struct.unpack(">I", data[4:8])[0], 16)
                    if len(data) < 8 + nfat * stride:
                        return False
                    cpus = {
                        struct.unpack(">I", data[8 + i * stride : 12 + i * stride])[0]
                        for i in range(nfat)
                    }
                    return want_cpu is None or want_cpu in cpus
                return False
            if system == "Linux":
                if len(data) < 20 or data[:4] != b"\x7fELF":
                    return False
                endian = "<" if data[5] == 1 else ">" if data[5] == 2 else ""
                if not endian:
                    return False
                machine = struct.unpack(endian + "H", data[18:20])[0]
                want_mach = 62 if arch == "x64" else 183 if arch == "arm64" else None
                return want_mach is None or machine == want_mach
            if system == "Windows":
                if len(data) < 64 or data[:2] != b"MZ":
                    return False
                pe_off = struct.unpack("<I", data[60:64])[0]
                stream.seek(pe_off)
                pe_hdr = stream.read(6)
                if len(pe_hdr) < 6 or pe_hdr[:4] != b"PE\x00\x00":
                    return False
                machine = struct.unpack("<H", pe_hdr[4:6])[0]
                want_mach = 0x8664 if arch == "x64" else 0xAA64 if arch == "arm64" else None
                return want_mach is None or machine == want_mach
    except OSError:
        return False
    return True


def _validate_extracted_binaries(extracted: Path, system: str, arch: str) -> None:
    allowed = _allowed_engine_binaries(system)
    candidates = [
        p
        for p in extracted.iterdir()
        if p.name.lower() in allowed and p.is_file() and not linked(p)
    ]
    if not candidates or not any(_is_compatible_binary(p, system, arch) for p in candidates):
        raise PreparationError(
            "polystrata_runtime_invalid",
            code=2,
            details=failure_details("setup_engine", "polystrata_runtime_invalid"),
        )


@dataclass
class DirectoryBackup:
    target_dir: Path
    _staging: Path
    _backup: Path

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
        obj = cls(target_dir, staging, backup)
        try:
            sync_directory(target_dir.parent)
        except OSError:
            obj.rollback()
            raise PreparationError("io_error", 4) from None
        return obj

    def commit(self) -> None:
        shutil.rmtree(self._staging, ignore_errors=True)

    def rollback(self) -> None:
        try:
            if os.path.lexists(self.target_dir):
                shutil.rmtree(self.target_dir, ignore_errors=True)
            if os.path.lexists(self._backup) and not os.path.lexists(self.target_dir):
                os.rename(self._backup, self.target_dir)
                try:
                    sync_directory(self.target_dir.parent)
                except OSError:
                    pass
        finally:
            if not os.path.lexists(self._backup):
                shutil.rmtree(self._staging, ignore_errors=True)


@dataclass
class PrebuiltPublish:
    target_dir: Path
    backend: str | None
    _staging: Path
    _backup: Path
    _had_prev: bool

    def commit(self) -> None:
        shutil.rmtree(self._staging, ignore_errors=True)

    def rollback(self) -> None:
        try:
            if os.path.lexists(self.target_dir):
                shutil.rmtree(self.target_dir, ignore_errors=True)
            if self._had_prev and os.path.lexists(self._backup) and not os.path.lexists(self.target_dir):
                os.rename(self._backup, self.target_dir)
                try:
                    sync_directory(self.target_dir.parent)
                except OSError:
                    pass
        finally:
            if not (self._had_prev and os.path.lexists(self._backup)):
                shutil.rmtree(self._staging, ignore_errors=True)


def _strip_single_root(names: list[str]) -> str | None:
    if not names or any("/" not in name for name in names):
        return None
    roots = {name.split("/", 1)[0] for name in names}
    return f"{next(iter(roots))}/" if len(roots) == 1 else None


def _extract_prebuilt_tar(archive_path: Path, target: Path, *, system: str) -> NewDirectory:
    try:
        with tarfile.open(archive_path, "r:gz") as pkg:
            members = pkg.getmembers()
    except TAR_ERRORS:
        raise PreparationError("engine_unpack_failed") from None

    raw_all, raw_files = [], []
    for member in members:
        safe = normalize_tar_name(member.name, is_dir=member.isdir())
        if safe is not None:
            raw_all.append(safe)
            if not member.isdir():
                raw_files.append(safe)
    prefix = (
        _strip_single_root(raw_files)
        if len({n.split("/", 1)[0] for n in raw_all}) == 1
        else None
    )

    def strip(name: str | None) -> str | None:
        if name is None or prefix is None:
            return name
        if name == prefix[:-1]:
            return None
        return name[len(prefix) :] if name.startswith(prefix) else name

    dirs, non_dirs, files, symlinks = {}, {}, set(), {}
    for member in members:
        safe = strip(normalize_tar_name(member.name, is_dir=member.isdir()))
        if safe is None:
            continue
        folded = safe.casefold()
        if member.isdir():
            if folded in non_dirs or (folded in dirs and dirs[folded] != safe):
                raise PreparationError("unsafe_archive_entry")
            dirs[folded] = safe
            continue
        if folded in dirs or folded in non_dirs:
            raise PreparationError("unsafe_archive_entry")
        if member.isreg():
            non_dirs[folded] = safe
            files.add(safe)
        elif member.issym():
            validate_tar_link(safe, member.linkname)
            non_dirs[folded] = safe
            symlinks[safe] = member.linkname
        elif member.islnk():
            ref = strip(normalize_tar_name(member.linkname, is_dir=False))
            if ref not in files:
                raise PreparationError("unsafe_archive_entry")
            non_dirs[folded] = safe
            files.add(safe)
        else:
            raise PreparationError("unsafe_archive_entry")

    parents: dict[str, str] = {}
    for name in [*dirs.values(), *non_dirs.values()]:
        parts = name.split("/")
        for i in range(1, len(parts)):
            parent_prefix = "/".join(parts[:i])
            if parent_prefix.casefold() in non_dirs:
                raise PreparationError("unsafe_archive_entry")
            if parents.setdefault(parent_prefix.casefold(), parent_prefix) != parent_prefix:
                raise PreparationError("unsafe_archive_entry")
    if not _has_platform_engine_binary(files, system):
        raise PreparationError(
            "polystrata_runtime_invalid",
            code=2,
            details=failure_details("setup_engine", "polystrata_runtime_invalid"),
        )
    resolve_virtual_symlinks(symlinks)

    output = NewDirectory(target)
    try:
        with tarfile.open(archive_path, "r:gz") as pkg:
            for member in pkg:
                safe = strip(normalize_tar_name(member.name, is_dir=member.isdir()))
                if safe is None:
                    continue
                if member.isdir():
                    output.directory(safe)
                elif member.isreg():
                    reader = pkg.extractfile(member)
                    if reader is None:
                        raise PreparationError("engine_unpack_failed")
                    with reader, output.stream(safe) as dst:
                        shutil.copyfileobj(reader, dst, 1024 * 1024)
                    if os.name != "nt" and (
                        (member.mode & 0o111)
                        or PurePosixPath(safe).name.lower() in _PREBUILT_EXEC_NAMES
                    ):
                        os.chmod(output.path / safe, 0o755)
                elif member.islnk():
                    ref = strip(normalize_tar_name(member.linkname, is_dir=False))
                    assert ref is not None
                    with (output.path / ref).open("rb") as src, output.stream(safe) as dst:
                        shutil.copyfileobj(src, dst, 1024 * 1024)
                    if os.name != "nt" and os.access(output.path / ref, os.X_OK):
                        os.chmod(output.path / safe, 0o755)
                elif member.issym():
                    rel = PurePosixPath(safe)
                    if rel.parent != PurePosixPath("."):
                        output.directory(str(rel.parent))
                    os.symlink(member.linkname, output.path / safe)
    except TAR_ERRORS:
        raise PreparationError("engine_unpack_failed") from None
    output.check()
    root_resolved = output.path.resolve(strict=True)
    for rel_name in symlinks:
        try:
            resolved = (output.path / rel_name).resolve(strict=False)
        except (OSError, RuntimeError):
            raise PreparationError("unsafe_archive_entry") from None
        if not resolved.is_relative_to(root_resolved):
            raise PreparationError("unsafe_archive_entry")
    return output


def _extract_prebuilt_zip(archive_path: Path, target: Path, *, system: str) -> NewDirectory:
    try:
        with zipfile.ZipFile(archive_path) as pkg:
            entries = zip_entries(pkg)
            prefix = _strip_single_root(list(entries))
            mapped = {
                (name[len(prefix) :] if prefix and name.startswith(prefix) else name): info
                for name, info in entries.items()
            }
            if not _has_platform_engine_binary(mapped, system):
                raise PreparationError(
                    "polystrata_runtime_invalid",
                    code=2,
                    details=failure_details("setup_engine", "polystrata_runtime_invalid"),
                )
            output = NewDirectory(target)
            for rel, info in sorted(mapped.items()):
                with pkg.open(info) as src, output.stream(rel) as dst:
                    shutil.copyfileobj(src, dst, 1024 * 1024)
                if os.name != "nt" and (
                    ((info.external_attr >> 16) & 0o111)
                    or PurePosixPath(rel).name.lower() in _PREBUILT_EXEC_NAMES
                ):
                    os.chmod(output.path / rel, 0o755)
    except zipfile.BadZipFile:
        raise PreparationError("engine_unpack_failed") from None
    return output


def _infer_prebuilt_backend(
    extracted: Path,
    system: str,
    requested_backend: str | None,
    archive_name: str = "",
) -> str | None:
    if requested_backend in ("metal", "cuda", "hip"):
        return requested_backend
    build_json = extracted / "BUILD.json"
    if build_json.is_file() and not linked(build_json):
        try:
            meta = json.loads(build_json.read_text(encoding="utf-8"))
        except (OSError, ValueError, UnicodeError):
            meta = None
        if isinstance(meta, dict):
            raw = str(meta.get("backend") or "").strip().lower()
            if raw in ("metal", "cuda", "hip"):
                return raw
            if raw == "rocm":
                return "hip"
            if meta.get("cuda"):
                return "cuda"
            if meta.get("hip") or meta.get("rocm"):
                return "hip"
    lower_name = archive_name.lower()
    if "hip" in lower_name or "rocm" in lower_name:
        return "hip"
    if "cuda" in lower_name:
        return "cuda"
    if system == "Darwin" or "macos" in lower_name:
        return "metal"
    if system == "Windows" and "strata-poly-windows" in lower_name:
        return "cuda"
    return None


def _ensure_build_json_backend(extracted: Path, backend: str | None) -> None:
    if not backend:
        return
    build_json = extracted / "BUILD.json"
    meta: dict = {}
    if build_json.is_file() and not linked(build_json):
        try:
            parsed = json.loads(build_json.read_text(encoding="utf-8"))
            if isinstance(parsed, dict):
                meta = parsed
        except (OSError, ValueError, UnicodeError):
            meta = {}
    if not meta.get("backend"):
        meta["backend"] = backend
        build_json.write_text(
            json.dumps(meta, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
        )


def install_prebuilt_binary(
    out_path: Path,
    *,
    prebuilt_source: str,
    expected_sha256: str | None,
    system: str,
    arch: str = "",
    requested_backend: str | None,
    timeout_seconds: float,
    proxy_origin: str | None,
    client,
    emitter: ProgressEmitter,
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
        if local_archive is not None:
            archive_path = staging / local_archive.name
            size, digest = _copy_and_sha256(local_archive, archive_path)
            if expected_sha256 is not None and digest != expected_sha256:
                raise PreparationError(
                    "engine_checksum_mismatch",
                    details=failure_details("verify", "engine_checksum_mismatch"),
                )
            emitter.update(
                "setup_engine",
                size,
                size,
                step=3,
                step_total=4,
                percent=100.0,
                detail="extracting prebuilt strata-poly",
                force=True,
            )
        else:
            assert remote_src is not None
            archive_path = staging / remote_src.filename

            def _fetch(active_client):
                with archive_path.open("wb") as stream:
                    download_to_stream(
                        active_client,
                        remote_src.download_url,
                        stream,
                        expected_sha256=expected_sha256,
                        emitter=emitter,
                        download_stage="setup_engine",
                        verify_stage="setup_engine",
                        step=3,
                        step_total=4,
                        detail="downloading prebuilt strata-poly",
                    )
                    stream.flush()
                    os.fsync(stream.fileno())

            run_with_client(timeout_seconds, client, _fetch, proxy_origin=proxy_origin)

        extracted_dir = staging / "extracted"
        output = (
            _extract_prebuilt_tar(archive_path, extracted_dir, system=system)
            if kind == "tar_gz"
            else _extract_prebuilt_zip(archive_path, extracted_dir, system=system)
        )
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
        pub = PrebuiltPublish(target_dir, effective_backend, staging, backup, had_prev)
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
