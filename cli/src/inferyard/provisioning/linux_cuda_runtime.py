"""Linux CUDA runtime archive resolution and shared-library extraction helpers."""

from __future__ import annotations

from dataclasses import dataclass
import os
from pathlib import Path, PurePosixPath
import shutil
import tarfile
import zipfile

from inferyard.provisioning.engine_source import EngineSource, parse_engine_source
from inferyard.provisioning.engine_source_download import validate_sha256
from inferyard.provisioning.preparation_io import NewDirectory, PreparationError
from inferyard.provisioning.runtime_archive import (
    TAR_ERRORS,
    normalize_tar_name,
    resolve_virtual_symlinks,
    validate_tar_link,
    zip_entries,
)

PRISM_LINUX_CUDA_12_8_URL = (
    "https://github.com/PrismML-Eng/llama.cpp/releases/download/"
    "prism-b12232-f702476/llama-prism-b12232-f702476-bin-linux-cuda-12.8-x64.tar.gz"
)
PRISM_LINUX_CUDA_12_8_BYTES = 227998718
UPSTREAM_B12973_LINUX_CUDA_12_8_URL = (
    "https://github.com/ggml-org/llama.cpp/releases/download/"
    "b12973/llama-b12973-bin-ubuntu-cuda-12.8-x64.tar.gz"
)
UPSTREAM_B12973_LINUX_CUDA_12_8_BYTES = 229761544
LINUX_CUDA_12_8_CUDART_URL = (
    "https://files.pythonhosted.org/packages/0d/9b/"
    "a997b638fcd068ad6e4d53b8551a7d30fe8b404d6f1804abf1df69838932/"
    "nvidia_cuda_runtime_cu12-12.8.90-py3-none-manylinux2014_x86_64.manylinux_2_17_x86_64.whl"
)
LINUX_CUDA_12_8_CUDART_SHA256 = (
    "adade8dcbd0edf427b7204d480d6066d33902cab2a4707dcfc48a2d0fd44ab90"
)
LINUX_CUDA_12_8_CUDART_BYTES = 954765

LINUX_CUDA_12_8_CUBLAS_URL = (
    "https://files.pythonhosted.org/packages/8f/b0/"
    "343560086301700f0009f8155413771e775e6e2af5bb8d73e2b895c08159/"
    "nvidia_cublas_cu12-12.8.5.5-py3-none-manylinux_2_27_x86_64.whl"
)
LINUX_CUDA_12_8_CUBLAS_SHA256 = (
    "9dfc0b26e565683cb15b7e273a0757ea4237948291036710a41e42207eba3e0b"
)
LINUX_CUDA_12_8_CUBLAS_BYTES = 594346061

_KNOWN_ARCHIVE_BYTES: dict[str, int] = {
    PRISM_LINUX_CUDA_12_8_URL: PRISM_LINUX_CUDA_12_8_BYTES,
    UPSTREAM_B12973_LINUX_CUDA_12_8_URL: UPSTREAM_B12973_LINUX_CUDA_12_8_BYTES,
    LINUX_CUDA_12_8_CUDART_URL: LINUX_CUDA_12_8_CUDART_BYTES,
    LINUX_CUDA_12_8_CUBLAS_URL: LINUX_CUDA_12_8_CUBLAS_BYTES,
}
_LINUX_CUDA_12_8_ENGINE_URLS = frozenset(
    {PRISM_LINUX_CUDA_12_8_URL, UPSTREAM_B12973_LINUX_CUDA_12_8_URL}
)


def known_archive_bytes(url: str) -> int | None:
    return _KNOWN_ARCHIVE_BYTES.get(url)


@dataclass(frozen=True, slots=True)
class RuntimeArchiveSpec:
    source: EngineSource
    expected_sha256: str | None = None
    known_bytes: int | None = None


def _as_optional_list(value) -> list[str]:
    if value is None:
        return []
    if isinstance(value, str):
        return [value]
    if isinstance(value, (list, tuple)) and all(isinstance(item, str) for item in value):
        return list(value)
    raise PreparationError("invalid_input")


def default_linux_cuda_runtime_specs(engine_url: str) -> list[RuntimeArchiveSpec]:
    if engine_url not in _LINUX_CUDA_12_8_ENGINE_URLS:
        return []
    return [
        RuntimeArchiveSpec(
            parse_engine_source(url), sha, size
        )
        for url, sha, size in (
            (LINUX_CUDA_12_8_CUDART_URL, LINUX_CUDA_12_8_CUDART_SHA256, LINUX_CUDA_12_8_CUDART_BYTES),
            (LINUX_CUDA_12_8_CUBLAS_URL, LINUX_CUDA_12_8_CUBLAS_SHA256, LINUX_CUDA_12_8_CUBLAS_BYTES),
        )
    ]


def _make_spec(url, sha=None, raw_bytes=None) -> RuntimeArchiveSpec:
    parsed = parse_engine_source(url)
    known = int(raw_bytes) if type(raw_bytes) is int and raw_bytes > 0 else known_archive_bytes(parsed.url)
    return RuntimeArchiveSpec(parsed, expected_sha256=validate_sha256(sha), known_bytes=known)


def normalize_runtime_specs(
    engine_url: str,
    *,
    runtime_profile: str | None = None,
    runtime_url=None,
    runtime_expected_sha256=None,
    runtime_sources=None,
) -> list[RuntimeArchiveSpec]:
    """Normalize explicit runtime archives or attach default Linux CUDA 12.8 runtime wheels."""
    specs: list[RuntimeArchiveSpec] = []
    if runtime_sources is not None:
        if not isinstance(runtime_sources, (list, tuple)):
            raise PreparationError("invalid_input")
        for item in runtime_sources:
            if isinstance(item, str):
                specs.append(_make_spec(item))
            elif isinstance(item, dict):
                specs.append(
                    _make_spec(
                        item.get("source_url") or item.get("url"),
                        item.get("expected_sha256") or item.get("sha256"),
                        item.get("bytes"),
                    )
                )
            else:
                raise PreparationError("invalid_input")
    else:
        urls = _as_optional_list(runtime_url)
        shas = _as_optional_list(runtime_expected_sha256)
        if shas and len(shas) != len(urls):
            raise PreparationError("invalid_input")
        specs = [_make_spec(u, s) for u, s in zip(urls, shas or [None] * len(urls), strict=True)]

    if runtime_profile is not None and len(specs) > 1:
        raise PreparationError("invalid_input")
    if runtime_profile is None and not specs:
        return default_linux_cuda_runtime_specs(engine_url)
    return specs


def runtime_part_names(engine_part_name: str, specs: list[RuntimeArchiveSpec]) -> list[str]:
    """Build unique, deterministic .part filenames for staged runtime archives."""
    used = {engine_part_name}
    names: list[str] = []
    for idx, spec in enumerate(specs):
        candidate = spec.source.filename + ".part"
        if candidate in used:
            candidate = (
                spec.source.filename + ".runtime.part"
                if len(specs) == 1
                else f"runtime_{idx:02d}_{spec.source.filename}.part"
            )
        used.add(candidate)
        names.append(candidate)
    return names


def engine_part_names_from_params(params: dict) -> set[str]:
    """Return allowed .part filenames in an engine download directory for --resume."""
    try:
        source = parse_engine_source(params.get("source_url"))
        specs = normalize_runtime_specs(
            source.url,
            runtime_profile=params.get("runtime_profile"),
            runtime_url=params.get("runtime_source_url"),
            runtime_expected_sha256=params.get("runtime_expected_sha256"),
            runtime_sources=params.get("runtime_sources"),
        )
    except PreparationError:
        return set()
    engine_part = source.filename + ".part"
    return {engine_part, *runtime_part_names(engine_part, specs)}


def _is_shared_lib_filename(filename: str) -> bool:
    return filename.startswith("lib") and (filename.endswith(".so") or ".so." in filename)


@dataclass(frozen=True, slots=True)
class _RuntimeLibEntry:
    archive_path: Path
    archive_kind: str
    member_name: str
    basename: str
    size: int
    symlink_target: str | None = None


def scan_runtime_shared_libs(archive_paths: list[Path]) -> list[_RuntimeLibEntry]:
    """Validate runtime archives (.whl/.zip/.tar.gz) and list shared libraries before extraction."""
    planned: list[_RuntimeLibEntry] = []
    seen_by_name: dict[str, tuple[int, str | None]] = {}

    def _record(
        archive_path: Path, kind: str, member: str, base: str, size: int, link: str | None = None
    ) -> None:
        sig = (-1, link) if link is not None else (size, None)
        if seen_by_name.setdefault(base, sig) != sig:
            raise PreparationError("runtime_library_collision")
        planned.append(_RuntimeLibEntry(archive_path, kind, member, base, size, link))

    for archive_path in archive_paths:
        lower = archive_path.name.lower()
        before = len(planned)
        if lower.endswith((".whl", ".zip")):
            try:
                with zipfile.ZipFile(archive_path) as package:
                    entries = zip_entries(package)
            except zipfile.BadZipFile:
                raise PreparationError("engine_unpack_failed") from None
            for member_name, info in sorted(entries.items()):
                base = PurePosixPath(member_name).name
                if _is_shared_lib_filename(base):
                    _record(archive_path, "zip", member_name, base, info.file_size)
        elif lower.endswith((".tar.gz", ".tgz")):
            symlinks: dict[str, str] = {}
            try:
                with tarfile.open(archive_path, "r:gz") as package:
                    members = package.getmembers()
            except TAR_ERRORS:
                raise PreparationError("engine_unpack_failed") from None
            for member in members:
                safe_name = normalize_tar_name(member.name, is_dir=member.isdir())
                if safe_name is None or member.isdir():
                    continue
                base = PurePosixPath(safe_name).name
                if member.issym():
                    validate_tar_link(safe_name, member.linkname)
                    symlinks[safe_name] = member.linkname
                    if _is_shared_lib_filename(base) and "/" not in member.linkname:
                        _record(
                            archive_path, "tar_gz", safe_name, base, 0,
                            PurePosixPath(member.linkname).name,
                        )
                elif member.isreg() and _is_shared_lib_filename(base):
                    _record(archive_path, "tar_gz", safe_name, base, member.size)
            resolve_virtual_symlinks(symlinks)
        else:
            raise PreparationError("engine_unpack_failed")
        if len(planned) == before:
            raise PreparationError("runtime_asset_mismatch")
    return planned


def install_runtime_shared_libs(
    planned: list[_RuntimeLibEntry], output: NewDirectory, engine_rel: str
) -> list[str]:
    """Extract validated shared libraries alongside the engine binary ($ORIGIN)."""
    if not planned:
        return []
    parent = PurePosixPath(engine_rel).parent

    def _rel(name: str) -> str:
        return str(parent / name) if parent != PurePosixPath(".") else name

    written: set[str] = set()
    by_archive: dict[Path, list[_RuntimeLibEntry]] = {}
    for item in planned:
        by_archive.setdefault(item.archive_path, []).append(item)

    def _install_entry(item: _RuntimeLibEntry, reader_fn) -> None:
        if item.basename in written:
            return
        rel_target = _rel(item.basename)
        dest = output.path / rel_target
        if os.path.lexists(dest):
            raise PreparationError("runtime_library_collision")
        if item.symlink_target is not None:
            os.symlink(item.symlink_target, dest)
        else:
            reader = reader_fn()
            if reader is None:
                raise PreparationError("engine_unpack_failed")
            with reader, output.stream(rel_target) as dst:
                shutil.copyfileobj(reader, dst, 1024 * 1024)
            if os.name != "nt":
                os.chmod(dest, 0o755)
        written.add(item.basename)

    for archive_path, entries in by_archive.items():
        if entries[0].archive_kind == "zip":
            with zipfile.ZipFile(archive_path) as package:
                for item in entries:
                    _install_entry(item, lambda name=item.member_name: package.open(name))
        else:
            wanted = {item.member_name: item for item in entries}
            with tarfile.open(archive_path, "r:gz") as package:
                for member in package:
                    item = wanted.get(normalize_tar_name(member.name, is_dir=member.isdir()) or "")
                    if item is not None:
                        _install_entry(item, lambda m=member: package.extractfile(m))
    output.check()
    root_resolved = output.path.resolve(strict=True)
    for name in sorted(written):
        candidate = output.path / _rel(name)
        if candidate.is_symlink() and not candidate.resolve(strict=False).is_relative_to(root_resolved):
            raise PreparationError("unsafe_archive_entry")
    return sorted(written)
