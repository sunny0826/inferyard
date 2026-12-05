"""Offline archive member validation and safe extraction helpers."""

from collections.abc import Callable
import gzip
import hashlib
import os
from pathlib import PurePosixPath, PureWindowsPath
import re
import shutil
import stat
import tarfile
import zipfile
import zlib

from inferyard.provisioning.preparation_io import NewDirectory, PreparationError

NINFER_BINARIES = (
    "ninfer-kvmem-server",
    "ninfer-kvmem-server.exe",
    "ninfer-serve",
    "ninfer-serve.exe",
)
ENGINE_BINARIES = ("llama-server", "llama-server.exe", *NINFER_BINARIES)
TAR_ERRORS = (tarfile.TarError, gzip.BadGzipFile, EOFError, zlib.error)


LayoutCheck = Callable[[set[str] | dict[str, zipfile.ZipInfo]], bool]


def has_strata_terminal_layout(entries: set[str] | dict[str, zipfile.ZipInfo]) -> bool:
    """The official Strata Terminal archive ships bin/strata and serve/server.py at its root."""
    return ("bin/strata" in entries or "bin/strata.exe" in entries or "bin/strata.cmd" in entries) and "serve/server.py" in entries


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
        or any(
            re.fullmatch(r"(?:CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])(?:\..*)?", p, re.I)
            for p in parts
        )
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
    for folded in names:
        parts = folded.split("/")
        if any("/".join(parts[:i]) in files for i in range(1, len(parts))):
            raise PreparationError("unsafe_archive_entry")
    parents = {}
    for name in names.values():
        parts = name.split("/")
        for i in range(1, len(parts) + 1):
            prefix = "/".join(parts[:i])
            if parents.setdefault(prefix.casefold(), prefix) != prefix:
                raise PreparationError("unsafe_archive_entry")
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
    candidates = [
        rel for rel in relative_paths if PurePosixPath(rel).name.lower() in ENGINE_BINARIES
    ]
    if not candidates:
        raise PreparationError("engine_binary_missing")
    preferred_matches = sorted(
        rel
        for rel in candidates
        if PurePosixPath(rel).name.lower().endswith(".exe") == want_exe
    )
    return preferred_matches[0] if preferred_matches else sorted(candidates)[0]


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
        current = []
        pending = list(start.split("/"))
        hops = 0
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


def scan_tar_members(archive_path):
    dirs, non_dirs, files, symlinks = {}, {}, set(), {}
    try:
        with tarfile.open(archive_path, "r:gz") as package:
            members = package.getmembers()
    except TAR_ERRORS:
        raise PreparationError("engine_unpack_failed") from None
    for member in members:
        safe_name = normalize_tar_name(member.name, is_dir=member.isdir())
        if safe_name is None:
            continue
        folded = safe_name.casefold()
        if PurePosixPath(safe_name).name.casefold() in (
            "engine-prepare.json",
            "runtime-receipt.json",
            ".inferyard-managed-engine.json",
        ):
            raise PreparationError("unsafe_archive_entry")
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
            target = normalize_tar_name(member.linkname, is_dir=False)
            if target not in files:
                raise PreparationError("unsafe_archive_entry")
            non_dirs[folded] = safe_name
            files.add(safe_name)
        else:
            raise PreparationError("unsafe_archive_entry")
    parents = {}
    for name in [*dirs.values(), *non_dirs.values()]:
        parts = name.split("/")
        for i in range(1, len(parts)):
            prefix = "/".join(parts[:i])
            if prefix.casefold() in non_dirs:
                raise PreparationError("unsafe_archive_entry")
            if parents.setdefault(prefix.casefold(), prefix) != prefix:
                raise PreparationError("unsafe_archive_entry")
    resolve_virtual_symlinks(symlinks)
    return select_engine_binary(files), set(symlinks)


def extract_tar(archive_path, out) -> tuple[NewDirectory, str]:
    engine_rel, symlinks = scan_tar_members(archive_path)
    output = NewDirectory(out)
    try:
        with tarfile.open(archive_path, "r:gz") as package:
            for member in package:
                safe_name = normalize_tar_name(member.name, is_dir=member.isdir())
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
                    if os.name != "nt" and (member.mode & 0o111):
                        os.chmod(output.path / safe_name, 0o755)
                elif member.islnk():
                    target = normalize_tar_name(member.linkname, is_dir=False)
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
    for rel in symlinks:
        try:
            resolved = (output.path / rel).resolve(strict=False)
        except OSError, RuntimeError:
            raise PreparationError("unsafe_archive_entry") from None
        if not resolved.is_relative_to(root_resolved):
            raise PreparationError("unsafe_archive_entry")
    return output, engine_rel


def extract_zip(archive_path, out) -> tuple[NewDirectory, str]:
    try:
        with zipfile.ZipFile(archive_path) as package:
            entries = zip_entries(package)
            if any(
                PurePosixPath(name).name.casefold()
                in ("engine-prepare.json", "runtime-receipt.json", ".inferyard-managed-engine.json")
                for name in entries
            ):
                raise PreparationError("unsafe_archive_entry")
            engine_rel = select_engine_binary(entries)
            output = NewDirectory(out)
            for name, info in sorted(entries.items()):
                with package.open(info) as src, output.stream(name) as dst:
                    shutil.copyfileobj(src, dst, 1024 * 1024)
                if os.name != "nt" and ((info.external_attr >> 16) & 0o111):
                    os.chmod(output.path / name, 0o755)
    except zipfile.BadZipFile:
        raise PreparationError("engine_unpack_failed") from None
    return output, engine_rel


def install_binary(binary_path, filename, out) -> tuple[NewDirectory, str]:
    output = NewDirectory(out)
    with binary_path.open("rb") as src, output.stream(filename) as dst:
        shutil.copyfileobj(src, dst, 1024 * 1024)
    return output, filename
