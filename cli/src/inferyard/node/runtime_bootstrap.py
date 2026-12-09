"""Bootstrap, verify, and delegate node agent execution to the Go inferyardd binary."""

from __future__ import annotations

import hashlib
import hmac
import os
import re
import shutil
import subprocess
import sys
from collections.abc import Callable, Mapping, Sequence
from pathlib import Path
from typing import Protocol

from inferyard import __version__
from inferyard._io import atomic_write_bytes
from inferyard.node._common import RPCError, check_no_symlink_ancestors, read_json_dict
from inferyard.node.credentials import ensure_python_executable
from inferyard.node.runtime_artifact import (
    fetch_trusted_bytes, normalize_target_version, official_asset_name, official_release_urls,
    parse_sha256sums, resolve_platform_target, validate_proxy, validate_trusted_download_url,
)

type FetcherFn = Callable[[str, str | None], bytes]
_SEMVER_DIR_RE = re.compile(r"^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$")


class AgentRunner(Protocol):
    def __call__(self, argv: list[str], env: Mapping[str, str]) -> int: ...


def binary_name(target_os: str | None = None) -> str:
    is_win = os.name == "nt" if target_os is None else target_os.strip().lower() == "windows"
    return "inferyardd.exe" if is_win else "inferyardd"


def _is_valid_executable(path: Path, *, allow_symlink: bool = True) -> bool:
    try:
        if (not allow_symlink and path.is_symlink()) or not path.is_file():
            return False
        return os.name == "nt" or os.access(path, os.X_OK)
    except OSError:
        return False


def _supports_hub_flag(binary: Path) -> bool:
    try:
        completed = subprocess.run(
            [str(binary), "node", "connect", "--help"],
            capture_output=True,
            text=True,
            timeout=5,
            check=False,
        )
    except (OSError, subprocess.SubprocessError):
        return False
    return "-hub" in f"{completed.stdout}\n{completed.stderr}"


def _semver_key(name: str) -> tuple[int, int, int] | None:
    match = _SEMVER_DIR_RE.fullmatch(name)
    return (int(match.group(1)), int(match.group(2)), int(match.group(3))) if match else None


def _scan_semver_binaries(runtime_dir: Path, bin_name: str) -> list[Path]:
    try:
        entries = list(runtime_dir.iterdir())
    except OSError:
        return []
    candidates: list[tuple[tuple[int, int, int], Path]] = []
    for entry in entries:
        ver_key = _semver_key(entry.name)
        if ver_key is None or entry.is_symlink() or not entry.is_dir():
            continue
        candidate = entry / bin_name
        if _is_valid_executable(candidate, allow_symlink=False):
            candidates.append((ver_key, candidate.resolve()))
    candidates.sort(key=lambda item: item[0], reverse=True)
    return [path for _, path in candidates]


def _iter_staged_in_runtime(
    runtime_dir: Path, bin_name: str, target_version: str | None
) -> list[Path]:
    if not runtime_dir.is_dir() or runtime_dir.is_symlink():
        return []
    found: list[Path] = []
    if target_version is not None:
        version_dir = runtime_dir / target_version
        exact = version_dir / bin_name
        if not version_dir.is_symlink() and _is_valid_executable(exact, allow_symlink=False):
            found.append(exact.resolve())
    for path in _scan_semver_binaries(runtime_dir, bin_name):
        if path not in found:
            found.append(path)
    return found


def _find_migration_staged(state_dir: Path) -> Path | None:
    doc = read_json_dict(state_dir / "migration.json", allow_symlink=False)
    raw = doc.get("staged_binary") if doc is not None else None
    if not isinstance(raw, str) or not raw.strip():
        return None
    candidate = Path(raw).expanduser()
    return candidate.resolve() if _is_valid_executable(candidate, allow_symlink=False) else None


def _binary_semver(path: Path) -> tuple[int, int, int] | None:
    if (parent_ver := _semver_key(path.parent.name)) is not None:
        return parent_ver
    try:
        completed = subprocess.run(
            [str(path), "--version"],
            capture_output=True,
            text=True,
            timeout=5,
            check=False,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    for token in f"{completed.stdout} {completed.stderr}".split():
        if (parsed := _semver_key(token.lstrip("v"))) is not None:
            return parsed
    return None


def _local_candidates(resolved_state: Path, target_ver: str | None) -> list[Path]:
    candidates: list[Path] = []
    for staged in _iter_staged_in_runtime(resolved_state / "runtime", binary_name(), target_ver):
        if staged not in candidates:
            candidates.append(staged)
    if (migrated := _find_migration_staged(resolved_state)) is not None and migrated not in candidates:
        candidates.append(migrated)
    if (on_path := shutil.which("inferyardd")) is not None:
        resolved_path = Path(on_path).expanduser().resolve()
        if _is_valid_executable(resolved_path, allow_symlink=True) and resolved_path not in candidates:
            candidates.append(resolved_path)
    return candidates


def _candidate_meets_min_version(candidate: Path, min_key: tuple[int, int, int] | None) -> bool:
    if min_key is None:
        return True
    ver = _binary_semver(candidate)
    return ver is not None and ver >= min_key


def find_local_inferyardd(
    state_dir: Path,
    *,
    version: str | None = None,
    require_hub_flag: bool = False,
    min_version: str | None = None,
) -> Path | None:
    override = os.environ.get("INFERYARDD_BIN", "").strip()
    if override:
        candidate = Path(override).expanduser().resolve()
        if not _is_valid_executable(candidate, allow_symlink=True):
            raise RPCError(
                "inferyardd_not_found",
                f"INFERYARDD_BIN does not point to an executable file: {override}",
            )
        if require_hub_flag and not _supports_hub_flag(candidate):
            raise RPCError(
                "inferyardd_hub_flag_unsupported",
                f"INFERYARDD_BIN does not support --hub: {candidate}",
            )
        return candidate
    resolved_state = state_dir.expanduser().resolve()
    target_ver = normalize_target_version(version) if version is not None else None
    min_key = _semver_key(normalize_target_version(min_version)) if min_version is not None else None
    for candidate in _local_candidates(resolved_state, target_ver):
        if not _candidate_meets_min_version(candidate, min_key):
            continue
        if not require_hub_flag or _supports_hub_flag(candidate):
            return candidate
    return None


def _sync_migration_staged_binary(state_dir: Path, staged_bin: Path) -> None:
    mig_path = state_dir / "migration.json"
    doc = read_json_dict(mig_path, allow_symlink=False)
    if doc is None:
        return
    doc["staged_binary"] = str(staged_bin)
    from inferyard._io import atomic_write_json

    atomic_write_json(mig_path, doc, mode=0o600)


def _fetch_artifact(url: str, proxy: str | None, fetcher: FetcherFn | None) -> bytes:
    validate_trusted_download_url(url)
    return fetcher(url, proxy) if fetcher is not None else fetch_trusted_bytes(url, proxy=proxy)


def _download_and_stage(
    resolved_state: Path,
    ver: str,
    *,
    proxy: str | None,
    fetcher: FetcherFn | None,
    require_hub_flag: bool,
) -> Path:
    effective_proxy = validate_proxy(proxy)
    target_os, target_arch = resolve_platform_target()
    asset = official_asset_name(ver, target_os, target_arch)
    sums_url, bin_url = official_release_urls(ver, asset)

    expected = parse_sha256sums(_fetch_artifact(sums_url, effective_proxy, fetcher), asset)
    bin_raw = _fetch_artifact(bin_url, effective_proxy, fetcher)
    if not hmac.compare_digest(hashlib.sha256(bin_raw).hexdigest(), expected):
        raise RPCError("runtime_checksum_mismatch", f"SHA-256 mismatch for {asset}")

    dest = resolved_state / "runtime" / ver / binary_name(target_os)
    try:
        resolved_state.mkdir(parents=True, exist_ok=True)
        check_no_symlink_ancestors(dest, resolved_state, "runtime_symlink_refused")
        dest.parent.mkdir(parents=True, exist_ok=True)
        check_no_symlink_ancestors(dest, resolved_state, "runtime_symlink_refused")
    except ValueError as exc:
        raise RPCError("runtime_symlink_refused", str(exc)) from exc
    atomic_write_bytes(dest, bin_raw, prefix=".inferyardd.", suffix=".tmp", mode=0o700)
    if os.name != "nt":
        os.chmod(dest, 0o700)
    if require_hub_flag and not _supports_hub_flag(dest):
        raise RPCError(
            "inferyardd_hub_flag_unsupported",
            f"staged inferyardd does not support --hub: {dest}",
        )
    _sync_migration_staged_binary(resolved_state, dest)
    return dest


def ensure_inferyardd(
    state_dir: Path, *, version: str | None = None, proxy: str | None = None,
    fetcher: FetcherFn | None = None, require_hub_flag: bool = False,
) -> Path:
    resolved_state = state_dir.expanduser().resolve()
    requested_version = version or os.environ.get("INFERYARDD_VERSION", "").strip() or None
    target_ver = normalize_target_version(requested_version or __version__)
    local = find_local_inferyardd(
        resolved_state,
        version=requested_version,
        require_hub_flag=require_hub_flag,
        min_version=target_ver,
    )
    if local is not None:
        return local
    try:
        return _download_and_stage(
            resolved_state,
            target_ver,
            proxy=proxy,
            fetcher=fetcher,
            require_hub_flag=require_hub_flag,
        )
    except RPCError as exc:
        if exc.code == "runtime_download_failed" and requested_version is None and fetcher is None:
            fallback = find_local_inferyardd(
                resolved_state, version=None, require_hub_flag=require_hub_flag
            )
            if fallback is not None:
                return fallback
        raise


def connect_command(
    state_dir: Path, inferyardd_bin: Path | str, *, hubs: Sequence[str] = ()
) -> list[str]:
    argv = [str(inferyardd_bin), "node", "connect", "--state-dir", str(state_dir)]
    if hubs:
        from inferyard.node.join import normalize_hubs

        for hub in normalize_hubs(list(hubs)):
            argv.extend(["--hub", hub])
    return argv


def run_inferyardd_agent(
    state_dir: Path, *, hubs: Sequence[str] = (), runner: AgentRunner | None = None
) -> int:
    resolved_state = state_dir.expanduser().resolve()
    ensure_python_executable(resolved_state)
    binary = ensure_inferyardd(resolved_state, require_hub_flag=bool(hubs))
    argv = connect_command(resolved_state, binary, hubs=hubs)
    env = dict(os.environ)
    if not env.get("INFERYARD_PYTHON"):
        env["INFERYARD_PYTHON"] = sys.executable
    if runner is not None:
        return int(runner(argv, env))
    if os.name == "nt":
        return int(subprocess.run(argv, env=env, check=False).returncode)
    os.execvpe(argv[0], argv, env)
