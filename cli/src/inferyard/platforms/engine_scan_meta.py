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

from inferyard.platforms.local_engines.strata_python import read_pyvenv_cfg

ENGINE_BINARY_NAMES = frozenset({
    "llama-server", "llama-server.exe",
    "ninfer-kvmem-server", "ninfer-kvmem-server.exe",
    "ninfer-serve", "ninfer-serve.exe",
})
ENGINE_SCAN_DEPTH = 4

_RELEASE_TAG_RE = re.compile(r"/releases/download/([^/?#]+)/", re.IGNORECASE)
_PRISM_VER_RE = re.compile(r"(?:^|[^a-z0-9])(prism-b\d{3,6}(?:-[0-9a-f]{6,40})?)(?:$|[^a-z0-9])", re.IGNORECASE)
_BUILD_VER_RE = re.compile(r"(?:^|[^a-z0-9])(b\d{3,6})(?:$|[^a-z0-9])", re.IGNORECASE)
_SEMVER_RE = re.compile(r"(?:^|[^a-z0-9])v?(\d+\.\d+\.\d+(?:[.-][0-9A-Za-z]+)*)(?:$|[^a-z0-9])")
_VARIANT_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    ("cuda", re.compile(r"(?:^|[^a-z0-9])(cuda|cu1\d{2}|cudart)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("metal", re.compile(r"(?:^|[^a-z0-9])(metal|macos-arm64|darwin-arm64)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("vulkan", re.compile(r"(?:^|[^a-z0-9])(vulkan)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("rocm", re.compile(r"(?:^|[^a-z0-9])(rocm|hip)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("sycl", re.compile(r"(?:^|[^a-z0-9])(sycl)(?:$|[^a-z0-9])", re.IGNORECASE)),
    ("cpu", re.compile(r"(?:^|[^a-z0-9])(cpu)(?:$|[^a-z0-9])", re.IGNORECASE)),
)
_VENV_PACKAGE_BY_FAMILY = {"mlx-lm": "mlx-lm", "vllm": "vllm"}


def _read_json_dict(path: Path | None) -> dict[str, Any]:
    if path is None:
        return {}
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        return data if isinstance(data, dict) else {}
    except (OSError, UnicodeError, ValueError):
        return {}


def _extract_version(text: str) -> str | None:
    if not text:
        return None
    if tag_match := _RELEASE_TAG_RE.search(text):
        tag = tag_match.group(1).strip()
        if any(pat.search(tag) for pat in (_PRISM_VER_RE, _BUILD_VER_RE, _SEMVER_RE)):
            return tag
    for pat, lower in ((_PRISM_VER_RE, True), (_BUILD_VER_RE, True), (_SEMVER_RE, False)):
        if match := pat.search(text):
            return match.group(1).lower() if lower else match.group(1)
    return None


def extract_variant_from_text(text: str | None) -> str | None:
    return next((v for v, pat in _VARIANT_PATTERNS if pat.search(text)), None) if text else None


def compose_distribution(version: str | None, variant: str | None) -> str | None:
    return f"{version}-{variant}" if version and variant else (variant or version)


def is_path_within_roots(path: Path, allowed_roots: Sequence[Path] | None) -> bool:
    if not allowed_roots:
        return False
    try:
        resolved = path.resolve(strict=True)
    except OSError:
        return False
    for root in allowed_roots:
        try:
            if resolved.is_relative_to(root.resolve(strict=True)):
                return True
        except OSError:
            continue
    return False


def _archive_urls(doc: dict[str, Any]) -> list[str]:
    archives = doc.get("archives")
    if not isinstance(archives, list):
        return []
    return [
        url.strip()
        for item in archives
        if isinstance(item, dict) and isinstance(url := (item.get("source_url") or item.get("url")), str) and url.strip()
    ]


def _parse_py3_minor(raw: str | None) -> str | None:
    if not raw:
        return None
    parts = raw.split(".")
    return f"3.{parts[1]}" if len(parts) >= 2 and parts[0] == "3" and parts[1].isdigit() else None


def _read_venv_python_minor(venv_dir: Path) -> str | None:
    if not venv_dir.is_dir() or venv_dir.is_symlink():
        return None
    cfg_path = venv_dir / "pyvenv.cfg"
    if cfg_path.is_file() and not cfg_path.is_symlink():
        if ver := _parse_py3_minor((read_pyvenv_cfg(cfg_path) or {}).get("version")):
            return ver
    if (lib_dir := venv_dir / "lib").is_dir():
        for py_dir in sorted(lib_dir.glob("python3.*")):
            if ver := _parse_py3_minor(py_dir.name.removeprefix("python")):
                return ver
    return None


def _find_venv_dist_infos(venv_dir: Path, family: str) -> list[Path]:
    package = _VENV_PACKAGE_BY_FAMILY.get(family.strip().lower())
    if not package or not venv_dir.is_dir() or venv_dir.is_symlink():
        return []
    site_candidates = [p for p in (venv_dir / "Lib" / "site-packages",) if p.is_dir()]
    if (lib_dir := venv_dir / "lib").is_dir():
        site_candidates.extend(
            site for py_dir in sorted(lib_dir.glob("python*")) if (site := py_dir / "site-packages").is_dir()
        )
    prefixes = (f"{package.replace('-', '_')}-", f"{package}-")
    return [
        d for site in site_candidates for d in sorted(site.glob("*.dist-info"))
        if d.name.removesuffix(".dist-info").lower().startswith(prefixes)
    ]


def has_venv_package(venv_dir: Path, family: str) -> bool:
    return bool(_find_venv_dist_infos(venv_dir, family))


def read_venv_package_version(venv_dir: Path, family: str) -> str | None:
    for dist_info in _find_venv_dist_infos(venv_dir, family):
        try:
            version = importlib_metadata.PathDistribution(dist_info).version
        except (OSError, ValueError, KeyError):
            continue
        if isinstance(version, str) and version.strip():
            return version.strip()
    return None


def find_binary_receipt(
    entry_path: Path, target_path: Path, root_real: Path, resolve_controlled_file, safe_resolve_text
) -> str | None:
    """Locate runtime-receipt.json (preferred) or engine-prepare.json near an engine binary."""
    candidates = [entry_path.parent, entry_path.parent.parent]
    if target_path != entry_path:
        candidates.extend([target_path.parent, target_path.parent.parent])
    unique_parents = list(dict.fromkeys(candidates))
    for filename in ("runtime-receipt.json", "engine-prepare.json"):
        for parent in unique_parents:
            if (resolved := resolve_controlled_file(parent / filename, (root_real,))) is not None:
                return safe_resolve_text(resolved)
    return None


def _read_managed_receipt(directory: Path) -> dict[str, Any]:
    from inferyard.provisioning.managed_engine_receipt import read_managed_engine_receipt

    return read_managed_engine_receipt(directory) or {}


def _build_engine_meta(
    *, install_mode: str, managed: bool, deletable: bool, family: str,
    version: str | None, variant: str | None, python_ver: str | None = None,
) -> dict[str, Any]:
    meta: dict[str, Any] = {"install_mode": install_mode, "managed": managed, "deletable": deletable}
    for key, val in (
        ("family", family), ("version", version),
        ("distribution", compose_distribution(version, variant)), ("python", python_ver),
    ):
        if val:
            meta[key] = val
    return meta


def extract_binary_engine_meta(
    binary_path: Path, entry_path: Path, receipt_path: str | None, deletable_roots: Sequence[Path] | None = None
) -> dict[str, Any]:
    """Extract optional family, version, distribution, and managed flags for a binary engine."""
    receipt_file = Path(receipt_path) if receipt_path else None
    receipt_doc, prepare_doc, managed_doc = _read_json_dict(receipt_file), {}, {}
    for parent in (entry_path.parent, entry_path.parent.parent):
        cand = parent / "engine-prepare.json"
        if not prepare_doc and cand.is_file() and not cand.is_symlink():
            prepare_doc = _read_json_dict(cand)
        if not managed_doc:
            managed_doc = _read_managed_receipt(parent)

    bin_lower = binary_path.name.lower()
    inferred = "llama-cpp" if bin_lower.startswith("llama-server") else "ninfer" if bin_lower.startswith("ninfer-") else ""
    family = str(receipt_doc.get("family") or managed_doc.get("family") or prepare_doc.get("family") or inferred).strip()
    explicit_release = str(
        receipt_doc.get("engine_release") or prepare_doc.get("engine_release") or managed_doc.get("version") or ""
    ).strip()
    common = [
        *_archive_urls(receipt_doc),
        str(receipt_doc.get("source_url") or receipt_doc.get("engine_source_url") or ""),
        str(prepare_doc.get("source_url") or prepare_doc.get("engine_source_url") or ""),
        str(managed_doc.get("source_url") or ""),
        entry_path.parent.name,
        entry_path.parent.parent.name,
    ]
    version = explicit_release or next(
        (v for src in (*(str(d.get("version") or "") for d in (receipt_doc, prepare_doc, managed_doc)), *common) if (v := _extract_version(src))),
        None,
    )
    variant = next(
        (
            v for src in (
                *(str(d.get(k) or "") for k in ("mode", "profile", "runtime_profile") for d in (receipt_doc, prepare_doc)),
                *common,
            )
            if (v := extract_variant_from_text(src))
        ),
        None,
    )
    managed = bool(receipt_file is not None or prepare_doc or managed_doc)
    return _build_engine_meta(
        install_mode="binary", managed=managed, deletable=managed and is_path_within_roots(binary_path, deletable_roots),
        family=family, version=version, variant=variant,
    )


def extract_installation_engine_meta(
    inst_path: Path, installation_doc: dict[str, Any], deletable_roots: Sequence[Path] | None = None
) -> dict[str, Any]:
    """Extract optional metadata for an installation.json managed engine."""
    inst_dir = inst_path.parent
    managed_doc = _read_managed_receipt(inst_dir)
    family = str(installation_doc.get("family") or managed_doc.get("family") or "").strip()
    venv_dir = inst_dir / "venv"
    has_venv = venv_dir.is_dir() and not venv_dir.is_symlink()
    install_mode = "managed_venv" if has_venv else (str(managed_doc.get("install_mode") or "").strip() or "binary")
    version = read_venv_package_version(venv_dir, family) if has_venv else None
    if not version:
        raw_ver = installation_doc.get("version") or managed_doc.get("version")
        version = (
            raw_ver.strip() if isinstance(raw_ver, str) and raw_ver.strip()
            else _extract_version(str(managed_doc.get("source_url") or "")) or _extract_version(inst_dir.name)
        )
    return _build_engine_meta(
        install_mode=install_mode, managed=True, deletable=is_path_within_roots(inst_path, deletable_roots),
        family=family, version=version, variant=extract_variant_from_text(inst_dir.name),
        python_ver=_read_venv_python_minor(venv_dir) if has_venv else None,
    )


def scan_engine_root(
    root: Path, seen_paths: set[str], engines: list[dict], engine_sizes: dict[str, int], *,
    walk_bounded, resolve_controlled_file, safe_resolve_text,
    include_engine_meta: bool = False, deletable_roots: Sequence[Path] | None = None,
) -> int:
    """Walk one engine root and append discovered binary engines."""
    usage, counted = 0, set()
    for root_real, current_dir, entries in walk_bounded(root, ENGINE_SCAN_DEPTH):
        for entry in entries:
            if entry.name.lower() not in ENGINE_BINARY_NAMES:
                continue
            entry_path = current_dir / entry.name
            if (resolved := resolve_controlled_file(entry_path, (root_real,))) is None:
                continue
            try:
                st = resolved.stat()
            except OSError:
                continue
            if not stat.S_ISREG(st.st_mode) or (os.name != "nt" and (st.st_mode & 0o111) == 0):
                continue
            binary_path = safe_resolve_text(resolved)
            if binary_path not in seen_paths:
                seen_paths.add(binary_path)
                engine_sizes[binary_path] = int(st.st_size)
                receipt = find_binary_receipt(entry_path, resolved, root_real, resolve_controlled_file, safe_resolve_text)
                item: dict[str, Any] = {"path": binary_path, "receipt": receipt, "modified_ns": int(st.st_mtime_ns)}
                if include_engine_meta:
                    item.update(extract_binary_engine_meta(resolved, entry_path, receipt, deletable_roots))
                engines.append(item)
            if binary_path not in counted:
                counted.add(binary_path)
                usage += engine_sizes.get(binary_path, 0)
    return usage
