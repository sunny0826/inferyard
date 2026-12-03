"""Read-only engine metadata extraction from receipts, installation manifests, and managed venvs."""

from __future__ import annotations

import importlib.metadata as importlib_metadata
import json
import os
import re
import stat
from collections.abc import Sequence
from pathlib import Path
from typing import Any

ENGINE_BINARY_NAMES = frozenset(
    {
        "llama-server",
        "llama-server.exe",
        "ninfer-kvmem-server",
        "ninfer-kvmem-server.exe",
        "ninfer-serve",
        "ninfer-serve.exe",
    }
)
ENGINE_SCAN_DEPTH = 4

_RELEASE_TAG_RE = re.compile(r"/releases/download/([^/?#]+)/", re.IGNORECASE)
_PRISM_VER_RE = re.compile(
    r"(?:^|[^a-z0-9])(prism-b\d{3,6}(?:-[0-9a-f]{6,40})?)(?:$|[^a-z0-9])", re.IGNORECASE
)
_BUILD_VER_RE = re.compile(r"(?:^|[^a-z0-9])(b\d{3,6})(?:$|[^a-z0-9])", re.IGNORECASE)
_SEMVER_RE = re.compile(
    r"(?:^|[^a-z0-9])v?(\d+\.\d+\.\d+(?:[.-][0-9A-Za-z]+)*)(?:$|[^a-z0-9])"
)
_VARIANT_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    ("cuda", re.compile(r"(?:^|[^a-z0-9])(cuda|cu1\d{2}|cudart)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("metal", re.compile(r"(?:^|[^a-z0-9])(metal|macos-arm64|darwin-arm64)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("vulkan", re.compile(r"(?:^|[^a-z0-9])(vulkan)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("rocm", re.compile(r"(?:^|[^a-z0-9])(rocm|hip)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("sycl", re.compile(r"(?:^|[^a-z0-9])(sycl)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("cpu", re.compile(r"(?:^|[^a-z0-9])(cpu)(?:$|[^a-z0-9])", re.IGNORECASE)),
)
_VENV_PACKAGE_BY_FAMILY = {
    "mlx-lm": "mlx-lm",
    "vllm": "vllm",
}


def _read_json_dict(path: Path | None) -> dict[str, Any]:
    if path is None:
        return {}
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeError, ValueError):
        return {}
    return data if isinstance(data, dict) else {}


def _extract_version(text: str) -> str | None:
    if not text:
        return None
    if tag_match := _RELEASE_TAG_RE.search(text):
        tag = tag_match.group(1).strip()
        if _PRISM_VER_RE.search(tag) or _BUILD_VER_RE.search(tag) or _SEMVER_RE.search(tag):
            return tag
    if match := _PRISM_VER_RE.search(text):
        return match.group(1).lower()
    if match := _BUILD_VER_RE.search(text):
        return match.group(1).lower()
    if match := _SEMVER_RE.search(text):
        return match.group(1)
    return None


def _extract_variant(text: str) -> str | None:
    if not text:
        return None
    for variant, pattern in _VARIANT_PATTERNS:
        if pattern.search(text):
            return variant
    return None


def compose_distribution(version: str | None, variant: str | None) -> str | None:
    if version and variant:
        return f"{version}-{variant}"
    return variant or version


def extract_variant_from_text(text: str | None) -> str | None:
    return _extract_variant(text or "")


def read_venv_package_version(venv_dir: Path, family: str) -> str | None:
    return _read_venv_package_version(venv_dir, family)


def has_venv_package(venv_dir: Path, family: str) -> bool:
    return bool(_find_venv_dist_infos(venv_dir, family))


def is_path_within_roots(path: Path, allowed_roots: Sequence[Path] | None) -> bool:
    return _is_within_roots(path, allowed_roots)


def _archive_urls(doc: dict[str, Any]) -> list[str]:
    archives = doc.get("archives")
    if not isinstance(archives, list):
        return []
    urls: list[str] = []
    for item in archives:
        if isinstance(item, dict):
            url = item.get("source_url") or item.get("url")
            if isinstance(url, str) and url.strip():
                urls.append(url.strip())
    return urls


def _is_within_roots(path: Path, allowed_roots: Sequence[Path] | None) -> bool:
    if not allowed_roots:
        return False
    try:
        resolved = path.resolve(strict=True)
    except OSError:
        return False
    for root in allowed_roots:
        try:
            root_real = root.resolve(strict=True)
        except OSError:
            continue
        if resolved.is_relative_to(root_real):
            return True
    return False


def _read_venv_python_minor(venv_dir: Path) -> str | None:
    if not venv_dir.is_dir() or venv_dir.is_symlink():
        return None
    pyvenv_cfg = venv_dir / "pyvenv.cfg"
    if pyvenv_cfg.is_file() and not pyvenv_cfg.is_symlink():
        try:
            for line in pyvenv_cfg.read_text(encoding="utf-8", errors="ignore").splitlines():
                key, sep, val = line.partition("=")
                if sep and key.strip().lower() == "version":
                    parts = val.strip().split(".")
                    if len(parts) >= 2 and parts[0] == "3" and parts[1].isdigit():
                        return f"3.{parts[1]}"
        except OSError:
            pass
    lib_dir = venv_dir / "lib"
    if lib_dir.is_dir():
        for py_dir in sorted(lib_dir.glob("python3.*")):
            suffix = py_dir.name.removeprefix("python")
            parts = suffix.split(".")
            if len(parts) >= 2 and parts[0] == "3" and parts[1].isdigit():
                return f"3.{parts[1]}"
    return None


def _find_venv_dist_infos(venv_dir: Path, family: str) -> list[Path]:
    package = _VENV_PACKAGE_BY_FAMILY.get(family.strip().lower())
    if not package or not venv_dir.is_dir() or venv_dir.is_symlink():
        return []
    site_candidates: list[Path] = []
    win_site = venv_dir / "Lib" / "site-packages"
    if win_site.is_dir():
        site_candidates.append(win_site)
    lib_dir = venv_dir / "lib"
    if lib_dir.is_dir():
        for py_dir in sorted(lib_dir.glob("python*")):
            site = py_dir / "site-packages"
            if site.is_dir():
                site_candidates.append(site)
    normalized = package.replace("-", "_")
    matches: list[Path] = []
    for site in site_candidates:
        for dist_info in sorted(site.glob("*.dist-info")):
            stem = dist_info.name.removesuffix(".dist-info").lower()
            if stem.startswith(f"{normalized}-") or stem.startswith(f"{package}-"):
                matches.append(dist_info)
    return matches


def _read_venv_package_version(venv_dir: Path, family: str) -> str | None:
    for dist_info in _find_venv_dist_infos(venv_dir, family):
        try:
            version = importlib_metadata.PathDistribution(dist_info).version
        except (OSError, ValueError, KeyError):
            continue
        if isinstance(version, str) and version.strip():
            return version.strip()
    return None


def find_binary_receipt(
    entry_path: Path,
    target_path: Path,
    root_real: Path,
    resolve_controlled_file,
    safe_resolve_text,
) -> str | None:
    """Locate runtime-receipt.json (preferred) or engine-prepare.json near an engine binary."""
    candidates = [entry_path.parent, entry_path.parent.parent]
    if target_path != entry_path:
        candidates.extend([target_path.parent, target_path.parent.parent])
    unique_parents: list[Path] = []
    for parent in candidates:
        if parent not in unique_parents:
            unique_parents.append(parent)
    for filename in ("runtime-receipt.json", "engine-prepare.json"):
        for parent in unique_parents:
            resolved = resolve_controlled_file(parent / filename, (root_real,))
            if resolved is not None:
                return safe_resolve_text(resolved)
    return None


def _read_managed_receipt(directory: Path) -> dict[str, Any]:
    from inferyard.provisioning.managed_engine_receipt import read_managed_engine_receipt

    return read_managed_engine_receipt(directory) or {}


def extract_binary_engine_meta(
    binary_path: Path,
    entry_path: Path,
    receipt_path: str | None,
    deletable_roots: Sequence[Path] | None = None,
) -> dict[str, Any]:
    """Extract optional family, version, distribution, and managed flags for a binary engine."""
    receipt_file = Path(receipt_path) if receipt_path else None
    receipt_doc = _read_json_dict(receipt_file)
    prepare_doc: dict[str, Any] = {}
    managed_doc: dict[str, Any] = {}
    for parent in (entry_path.parent, entry_path.parent.parent):
        candidate = parent / "engine-prepare.json"
        if not prepare_doc and candidate.is_file() and not candidate.is_symlink():
            prepare_doc = _read_json_dict(candidate)
        if not managed_doc:
            managed_doc = _read_managed_receipt(parent)

    bin_lower = binary_path.name.lower()
    inferred_family = (
        "llama-cpp"
        if bin_lower.startswith("llama-server")
        else "ninfer"
        if bin_lower.startswith("ninfer-")
        else ""
    )
    family = str(
        receipt_doc.get("family")
        or managed_doc.get("family")
        or prepare_doc.get("family")
        or inferred_family
    ).strip()

    explicit_release = str(
        receipt_doc.get("engine_release")
        or prepare_doc.get("engine_release")
        or managed_doc.get("version")
        or ""
    ).strip()
    version_sources = [
        str(receipt_doc.get("version") or ""),
        str(prepare_doc.get("version") or ""),
        str(managed_doc.get("version") or ""),
        *_archive_urls(receipt_doc),
        str(receipt_doc.get("source_url") or receipt_doc.get("engine_source_url") or ""),
        str(prepare_doc.get("source_url") or prepare_doc.get("engine_source_url") or ""),
        str(managed_doc.get("source_url") or ""),
        entry_path.parent.name,
        entry_path.parent.parent.name,
    ]
    version = explicit_release or next(
        (v for src in version_sources if (v := _extract_version(src))), None
    )

    variant_sources = [
        str(receipt_doc.get("mode") or ""),
        str(prepare_doc.get("mode") or ""),
        str(receipt_doc.get("profile") or ""),
        str(prepare_doc.get("profile") or ""),
        str(receipt_doc.get("runtime_profile") or prepare_doc.get("runtime_profile") or ""),
        *_archive_urls(receipt_doc),
        str(receipt_doc.get("source_url") or receipt_doc.get("engine_source_url") or ""),
        str(prepare_doc.get("source_url") or prepare_doc.get("engine_source_url") or ""),
        str(managed_doc.get("source_url") or ""),
        entry_path.parent.name,
        entry_path.parent.parent.name,
    ]
    variant = next((v for src in variant_sources if (v := _extract_variant(src))), None)

    distribution = None
    if version and variant:
        distribution = f"{version}-{variant}"
    elif variant:
        distribution = variant
    elif version:
        distribution = version

    managed = bool(receipt_file is not None or prepare_doc or managed_doc)
    deletable = managed and _is_within_roots(binary_path, deletable_roots)

    meta: dict[str, Any] = {
        "install_mode": "binary",
        "managed": managed,
        "deletable": deletable,
    }
    if family:
        meta["family"] = family
    if version:
        meta["version"] = version
    if distribution:
        meta["distribution"] = distribution
    return meta


def extract_installation_engine_meta(
    inst_path: Path,
    installation_doc: dict[str, Any],
    deletable_roots: Sequence[Path] | None = None,
) -> dict[str, Any]:
    """Extract optional metadata for an installation.json managed engine."""
    inst_dir = inst_path.parent
    managed_doc = _read_managed_receipt(inst_dir)
    family = str(installation_doc.get("family") or managed_doc.get("family") or "").strip()
    venv_dir = inst_dir / "venv"
    has_venv = venv_dir.is_dir() and not venv_dir.is_symlink()
    managed_mode = str(managed_doc.get("install_mode") or "").strip()
    install_mode = "managed_venv" if has_venv else (managed_mode or "binary")

    version = _read_venv_package_version(venv_dir, family) if has_venv else None
    if not version:
        raw_ver = installation_doc.get("version") or managed_doc.get("version")
        if isinstance(raw_ver, str) and raw_ver.strip():
            version = raw_ver.strip()
        else:
            version = _extract_version(str(managed_doc.get("source_url") or "")) or _extract_version(
                inst_dir.name
            )

    variant = _extract_variant(inst_dir.name)
    distribution = f"{version}-{variant}" if (version and variant) else (variant or version)
    deletable = _is_within_roots(inst_path, deletable_roots)

    meta: dict[str, Any] = {
        "install_mode": install_mode,
        "managed": True,
        "deletable": deletable,
    }
    if family:
        meta["family"] = family
    if version:
        meta["version"] = version
    if distribution:
        meta["distribution"] = distribution
    if has_venv and (py_ver := _read_venv_python_minor(venv_dir)):
        meta["python"] = py_ver
    return meta


def scan_engine_root(
    root: Path,
    seen_paths: set[str],
    engines: list[dict],
    engine_sizes: dict[str, int],
    *,
    walk_bounded,
    resolve_controlled_file,
    safe_resolve_text,
    include_engine_meta: bool = False,
    deletable_roots: Sequence[Path] | None = None,
) -> int:
    """Walk one engine root and append discovered binary engines."""
    usage = 0
    counted: set[str] = set()
    for root_real, current_dir, entries in walk_bounded(root, ENGINE_SCAN_DEPTH):
        for entry in entries:
            if entry.name.lower() not in ENGINE_BINARY_NAMES:
                continue
            entry_path = current_dir / entry.name
            resolved = resolve_controlled_file(entry_path, (root_real,))
            if resolved is None:
                continue
            try:
                file_stat = resolved.stat()
            except OSError:
                continue
            if not stat.S_ISREG(file_stat.st_mode):
                continue
            if os.name != "nt" and (file_stat.st_mode & 0o111) == 0:
                continue
            binary_path = safe_resolve_text(resolved)
            if binary_path not in seen_paths:
                seen_paths.add(binary_path)
                engine_sizes[binary_path] = int(file_stat.st_size)
                receipt = find_binary_receipt(
                    entry_path, resolved, root_real, resolve_controlled_file, safe_resolve_text
                )
                item: dict[str, Any] = {
                    "path": binary_path,
                    "receipt": receipt,
                    "modified_ns": int(file_stat.st_mtime_ns),
                }
                if include_engine_meta:
                    item.update(
                        extract_binary_engine_meta(resolved, entry_path, receipt, deletable_roots)
                    )
                engines.append(item)
            if binary_path not in counted:
                counted.add(binary_path)
                usage += engine_sizes.get(binary_path, 0)
    return usage
