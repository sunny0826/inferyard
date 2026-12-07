"""Offline archive member validation, source resolution, and safe extraction helpers."""

from __future__ import annotations

from collections.abc import Callable
from contextlib import contextmanager
import errno
import gzip
import hashlib
import os
from pathlib import Path, PurePosixPath, PureWindowsPath
import re
import shutil
import stat
import tarfile
import tempfile
from typing import Any
import zipfile
import zlib

from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.engine_source import EngineSource, parse_engine_source
from inferyard.provisioning.preparation_io import NewDirectory, PreparationError, new_path

NINFER_BINARIES = (
    "ninfer-kvmem-server", "ninfer-kvmem-server.exe", "ninfer-serve", "ninfer-serve.exe",
)
ENGINE_BINARIES = ("llama-server", "llama-server.exe", *NINFER_BINARIES)
TAR_ERRORS = (tarfile.TarError, gzip.BadGzipFile, EOFError, zlib.error)
_ENGINE_RESERVED_BASENAMES = frozenset(
    {"engine-prepare.json", "runtime-receipt.json", ".inferyard-managed-engine.json"}
)

LayoutCheck = Callable[[set[str] | dict[str, zipfile.ZipInfo]], bool]


def has_strata_terminal_layout(entries: set[str] | dict[str, zipfile.ZipInfo]) -> bool:
    """The official Strata Terminal archive ships bin/strata and serve/server.py at its root."""
    return (
        any(k in entries for k in ("bin/strata", "bin/strata.exe", "bin/strata.cmd"))
        and "serve/server.py" in entries
    )


def archive_kind(filename: str, *, strict: bool = True) -> str:
    lower = filename.lower()
    if lower.endswith(".zip"):
        return "zip"
    if lower.endswith((".tar.gz", ".tgz")) or not strict:
        return "tar_gz"
    raise PreparationError("invalid_engine_source")


def resolve_archive_source(
    source: str | None, default_url: str | None = None, *, strict_kind: bool = True
) -> tuple[EngineSource | None, Path | None, str]:
    raw = default_url if source is None else source
    if not isinstance(raw, str) or not raw.strip():
        raise PreparationError("invalid_engine_source")
    if "://" in raw:
        parsed = parse_engine_source(raw)
        return parsed, None, archive_kind(parsed.filename, strict=strict_kind)
    local_path = Path(raw).expanduser().absolute()
    try:
        info = local_path.stat()
    except OSError:
        raise PreparationError("invalid_engine_source") from None
    if not stat.S_ISREG(info.st_mode):
        raise PreparationError("invalid_engine_source")
    return None, local_path.resolve(strict=True), archive_kind(local_path.name, strict=strict_kind)


def copy_and_sha256(src: Path, dst: Path) -> tuple[int, str]:
    digest, size = hashlib.sha256(), 0
    with src.open("rb") as inp, dst.open("wb") as outp:
        while chunk := inp.read(1024 * 1024):
            outp.write(chunk)
            digest.update(chunk)
            size += len(chunk)
        outp.flush()
        os.fsync(outp.fileno())
    return size, digest.hexdigest()


def strip_single_root(
    names: list[str], *, require_any: tuple[str, ...] | None = None
) -> str | None:
    if not names or any("/" not in name for name in names):
        return None
    roots = {name.split("/", 1)[0] for name in names}
    if len(roots) != 1:
        return None
    prefix = next(iter(roots))
    if require_any is not None and not any(f"{prefix}/{marker}" in names for marker in require_any):
        return None
    return prefix + "/"


def _strip_prefix(name: str | None, prefix: str | None) -> str | None:
    if name is None or prefix is None:
        return name
    if name == prefix[:-1]:
        return None
    return name[len(prefix) :] if name.startswith(prefix) else name


def _check_parent_collisions(names, blocked_folded=()) -> None:
    parents: dict[str, str] = {}
    for name in names:
        parts = name.split("/")
        for i in range(1, len(parts) + 1):
            prefix = "/".join(parts[:i])
            folded = prefix.casefold()
            if (i < len(parts) and folded in blocked_folded) or parents.setdefault(folded, prefix) != prefix:
                raise PreparationError("unsafe_archive_entry")


def safe_member(name, *, directory=False):
    original = name
    if directory and name.endswith("/"):
        name = name[:-1]
    parts = name.split("/")
    if (
        not name
        or PurePosixPath(name).is_absolute()
        or PureWindowsPath(name).drive
        or any(c in original for c in '\\:\x00<>"|?*')
        or any(ord(c) < 32 for c in original)
        or any(p in ("", ".", "..") or p.endswith((".", " ")) for p in parts)
        or any(re.fullmatch(r"(?:CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])(?:\..*)?", p, re.I) for p in parts)
    ):
        raise PreparationError("unsafe_archive_entry")
    return name


def zip_entries(package):
    entries, names, files = {}, {}, set()
    for entry in package.infolist():
        name = safe_member(entry.orig_filename, directory=entry.is_dir())
        mode = (entry.external_attr >> 16) & 0o170000
        if mode not in (0, stat.S_IFDIR if entry.is_dir() else stat.S_IFREG) or entry.flag_bits & 1:
            raise PreparationError("unsafe_archive_entry")
        folded = name.casefold()
        if folded in names:
            raise PreparationError("unsafe_archive_entry")
        names[folded] = name
        if not entry.is_dir():
            entries[name] = entry
            files.add(folded)
    _check_parent_collisions(names.values(), files)
    return entries


def member_records(package, role):
    records = []
    for name, entry in sorted(zip_entries(package).items()):
        with package.open(entry) as stream:
            digest = hashlib.file_digest(stream, "sha256").hexdigest()
        records.append({"role": role, "path": name, "bytes": entry.file_size, "sha256": digest})
    return records


def select_engine_binary(relative_paths):
    want_exe = os.name == "nt"
    candidates = [rel for rel in relative_paths if PurePosixPath(rel).name.lower() in ENGINE_BINARIES]
    if not candidates:
        raise PreparationError("engine_binary_missing")
    preferred = sorted(rel for rel in candidates if PurePosixPath(rel).name.lower().endswith(".exe") == want_exe)
    return preferred[0] if preferred else sorted(candidates)[0]


def normalize_tar_name(raw_name, *, is_dir):
    name = raw_name
    while name.startswith("./"):
        name = name[2:]
    if is_dir and name in ("", "."):
        return None
    return safe_member(name, directory=is_dir)


def validate_tar_link(member_path, linkname):
    if not isinstance(linkname, str) or not linkname or "\x00" in linkname or "\\" in linkname:
        raise PreparationError("unsafe_archive_entry")
    if PurePosixPath(linkname).is_absolute() or PureWindowsPath(linkname).drive:
        raise PreparationError("unsafe_archive_entry")
    stack = list(PurePosixPath(member_path).parent.parts)
    for part in linkname.split("/"):
        if part in ("", "."):
            continue
        if part == "..":
            if not stack:
                raise PreparationError("unsafe_archive_entry")
            stack.pop()
        else:
            stack.append(part)


def resolve_virtual_symlinks(symlinks):
    folded_map = {path.casefold(): target for path, target in symlinks.items()}
    for start in symlinks:
        current, pending, hops = [], list(start.split("/")), 0
        while pending:
            part = pending.pop(0)
            if part in ("", "."):
                continue
            if part == "..":
                if not current:
                    raise PreparationError("unsafe_archive_entry")
                current.pop()
                continue
            current.append(part)
            key = "/".join(current).casefold()
            if key in folded_map:
                hops += 1
                if hops > 40:
                    raise PreparationError("unsafe_archive_entry")
                current.pop()
                pending = folded_map[key].split("/") + pending


def _scan_tar(
    archive_path: Path | str, *, strip_prefix_fn: Callable[[list[str]], str | None] | None = None,
    is_reserved: Callable[[str], bool] | None = None,
) -> tuple[set[str], set[str], str | None]:
    try:
        with tarfile.open(archive_path, "r:gz") as package:
            members = package.getmembers()
    except TAR_ERRORS:
        raise PreparationError("engine_unpack_failed") from None

    prefix: str | None = None
    if strip_prefix_fn is not None:
        raw = [(m, normalize_tar_name(m.name, is_dir=m.isdir())) for m in members]
        raw_all = [n for _, n in raw if n is not None]
        if len({n.split("/", 1)[0] for n in raw_all}) == 1:
            prefix = strip_prefix_fn([n for m, n in raw if n is not None and not m.isdir()])

    dirs, non_dirs, files, symlinks = {}, {}, set(), {}
    for member in members:
        safe_name = _strip_prefix(normalize_tar_name(member.name, is_dir=member.isdir()), prefix)
        if safe_name is None:
            continue
        if is_reserved is not None and is_reserved(safe_name):
            raise PreparationError("unsafe_archive_entry")
        folded = safe_name.casefold()
        if member.isdir():
            if folded in non_dirs or (folded in dirs and dirs[folded] != safe_name):
                raise PreparationError("unsafe_archive_entry")
            dirs[folded] = safe_name
            continue
        if folded in dirs or folded in non_dirs:
            raise PreparationError("unsafe_archive_entry")
        if member.isreg():
            non_dirs[folded] = safe_name
            files.add(safe_name)
        elif member.issym():
            validate_tar_link(safe_name, member.linkname)
            non_dirs[folded] = safe_name
            symlinks[safe_name] = member.linkname
        elif member.islnk():
            target = _strip_prefix(normalize_tar_name(member.linkname, is_dir=False), prefix)
            if target not in files:
                raise PreparationError("unsafe_archive_entry")
            non_dirs[folded] = safe_name
            files.add(safe_name)
        else:
            raise PreparationError("unsafe_archive_entry")

    _check_parent_collisions([*dirs.values(), *non_dirs.values()], non_dirs)
    resolve_virtual_symlinks(symlinks)
    return files, set(symlinks), prefix


def publish_staged_directory(staged: Path, target: Path) -> None:
    """Sync a staged output directory and atomically publish it to target on the same filesystem."""
    sync_directory(staged)
    if os.path.lexists(target):
        raise PreparationError("output_exists")
    try:
        os.rename(staged, target)
    except OSError as exc:
        if isinstance(exc, FileExistsError) or exc.errno in (errno.EEXIST, errno.ENOTEMPTY, errno.ENOTDIR):
            raise PreparationError("output_exists") from None
        raise
    sync_directory(target.parent)


@contextmanager
def _staged_output(out: Path | str):
    final_out = new_path(out)
    stage_root = Path(tempfile.mkdtemp(prefix=".archive-stage-", dir=final_out.parent))
    try:
        output = NewDirectory(stage_root / final_out.name)
        yield output
        publish_staged_directory(output.path, final_out)
        output.path = final_out
    finally:
        shutil.rmtree(stage_root, ignore_errors=True)


def extract_safe_tar(
    archive_path: Path | str, out: Path | str, *,
    strip_prefix_fn: Callable[[list[str]], str | None] | None = None,
    is_reserved: Callable[[str], bool] | None = None,
    validate_files: Callable[[set[str]], Any] | None = None,
    force_exec_names: frozenset[str] = frozenset(),
) -> tuple[NewDirectory, Any]:
    files, symlinks, prefix = _scan_tar(archive_path, strip_prefix_fn=strip_prefix_fn, is_reserved=is_reserved)
    validated = validate_files(files) if validate_files is not None else None
    with _staged_output(out) as output:
        try:
            with tarfile.open(archive_path, "r:gz") as package:
                for member in package:
                    safe_name = _strip_prefix(normalize_tar_name(member.name, is_dir=member.isdir()), prefix)
                    if safe_name is None:
                        continue
                    if member.isdir():
                        output.directory(safe_name)
                    elif member.isreg():
                        reader = package.extractfile(member)
                        if reader is None:
                            raise PreparationError("engine_unpack_failed")
                        with reader, output.stream(safe_name) as stream:
                            shutil.copyfileobj(reader, stream, 1024 * 1024)
                        if os.name != "nt" and ((member.mode & 0o111) or PurePosixPath(safe_name).name.lower() in force_exec_names):
                            os.chmod(output.path / safe_name, 0o755)
                    elif member.islnk():
                        target = _strip_prefix(normalize_tar_name(member.linkname, is_dir=False), prefix)
                        assert target is not None
                        with (output.path / target).open("rb") as src, output.stream(safe_name) as dst:
                            shutil.copyfileobj(src, dst, 1024 * 1024)
                        if os.name != "nt" and os.access(output.path / target, os.X_OK):
                            os.chmod(output.path / safe_name, 0o755)
                    elif member.issym():
                        rel = PurePosixPath(safe_name)
                        if rel.parent != PurePosixPath("."):
                            output.directory(str(rel.parent))
                        os.symlink(member.linkname, output.path / safe_name)
        except TAR_ERRORS:
            raise PreparationError("engine_unpack_failed") from None
        output.check()
        root_resolved = output.path.resolve(strict=True)
        for rel_name in symlinks:
            try:
                resolved = (output.path / rel_name).resolve(strict=False)
            except OSError, RuntimeError:
                raise PreparationError("unsafe_archive_entry") from None
            if not resolved.is_relative_to(root_resolved):
                raise PreparationError("unsafe_archive_entry")
    return output, validated


def extract_safe_zip(
    archive_path: Path | str, out: Path | str, *,
    strip_prefix_fn: Callable[[list[str]], str | None] | None = None,
    is_reserved: Callable[[str], bool] | None = None,
    validate_entries: Callable[[dict[str, zipfile.ZipInfo]], Any] | None = None,
    force_exec_names: frozenset[str] = frozenset(),
) -> tuple[NewDirectory, Any]:
    try:
        with zipfile.ZipFile(archive_path) as package:
            entries = zip_entries(package)
            prefix = strip_prefix_fn(list(entries)) if strip_prefix_fn is not None else None
            mapped: dict[str, zipfile.ZipInfo] = {}
            for name, info in entries.items():
                rel = name[len(prefix) :] if prefix and name.startswith(prefix) else name
                if is_reserved is not None and is_reserved(rel):
                    raise PreparationError("unsafe_archive_entry")
                mapped[rel] = info
            validated = validate_entries(mapped) if validate_entries is not None else None
            with _staged_output(out) as output:
                for rel, info in sorted(mapped.items()):
                    with package.open(info) as src, output.stream(rel) as dst:
                        shutil.copyfileobj(src, dst, 1024 * 1024)
                    if os.name != "nt" and (((info.external_attr >> 16) & 0o111) or PurePosixPath(rel).name.lower() in force_exec_names):
                        os.chmod(output.path / rel, 0o755)
    except zipfile.BadZipFile:
        raise PreparationError("engine_unpack_failed") from None
    return output, validated


def _is_engine_reserved(safe_name: str) -> bool:
    return PurePosixPath(safe_name).name.casefold() in _ENGINE_RESERVED_BASENAMES


def scan_tar_members(archive_path):
    files, symlinks, _ = _scan_tar(archive_path, is_reserved=_is_engine_reserved)
    return select_engine_binary(files), symlinks


def extract_tar(archive_path, out) -> tuple[NewDirectory, str]:
    return extract_safe_tar(archive_path, out, is_reserved=_is_engine_reserved, validate_files=select_engine_binary)


def extract_zip(archive_path, out) -> tuple[NewDirectory, str]:
    return extract_safe_zip(archive_path, out, is_reserved=_is_engine_reserved, validate_entries=select_engine_binary)


def install_binary(binary_path, filename, out) -> tuple[NewDirectory, str]:
    with _staged_output(out) as output:
        with binary_path.open("rb") as src, output.stream(filename) as dst:
            shutil.copyfileobj(src, dst, 1024 * 1024)
    return output, filename
