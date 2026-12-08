"""Trusted release artifact validation, HTTPS download, redirect checks, and SHA-256 parsing."""

from __future__ import annotations

import platform
import re
import urllib.error
import urllib.request
from email.message import Message
from typing import IO, TYPE_CHECKING
from urllib.parse import urljoin, urlsplit

from inferyard import __version__
from inferyard.node.diagnostics import sanitize_text
from inferyard.node.rpc import RPCError
from inferyard.provisioning.http_client import resolve_effective_proxy_origin, validate_proxy_origin
from inferyard.provisioning.preparation_io import PreparationError

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

RELEASE_BASE_URL = "https://github.com/sunny0826/inferyard/releases/download"
TRUSTED_DOWNLOAD_HOSTS: frozenset[str] = frozenset({
    "github.com",
    "api.github.com",
    "objects.githubusercontent.com",
    "release-assets.githubusercontent.com",
    "github-releases.githubusercontent.com",
})
FORBIDDEN_ARTIFACT_KEYS: frozenset[str] = frozenset({"download_url", "url", "sha256", "checksum"})
SUPPORTED_TARGETS: frozenset[tuple[str, str]] = frozenset({
    ("darwin", "arm64"),
    ("darwin", "amd64"),
    ("linux", "amd64"),
    ("linux", "arm64"),
    ("windows", "amd64"),
})

_MIGRATION_ID_RE = re.compile(r"^[A-Za-z0-9._-]{1,64}$")
_SEMVER_RE = re.compile(r"^v?((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*))$")
_SHA256_LINE_RE = re.compile(r"^([0-9a-fA-F]{64})\s+\*?(\S+)$")
_MAX_BINARY_BYTES = 256 * 1024 * 1024
_DEFAULT_PROBE_TIMEOUT_SECONDS = 60


def reject_forbidden_params(params: JSONRecord) -> None:
    if any(key in params for key in FORBIDDEN_ARTIFACT_KEYS):
        raise RPCError("invalid_request", "caller cannot supply download_url or sha256")


def validate_migration_id(raw: JSONValue) -> str:
    if not isinstance(raw, str) or not _MIGRATION_ID_RE.fullmatch(raw):
        raise RPCError("invalid_request", "invalid migration_id")
    return raw


def normalize_target_version(raw: JSONValue) -> str:
    if not isinstance(raw, str):
        raise RPCError("invalid_request", "invalid target_version")
    match = _SEMVER_RE.fullmatch(raw.strip())
    if match is None:
        raise RPCError("invalid_request", "invalid target_version")
    return match.group(1)


def validate_proxy(raw: JSONValue) -> str | None:
    if raw is None or raw == "":
        return None
    if not isinstance(raw, str):
        raise RPCError("invalid_request", "invalid proxy")
    try:
        return validate_proxy_origin(raw)
    except PreparationError as exc:
        raise RPCError("invalid_request", "invalid proxy") from exc


def validate_probe_timeout(raw: JSONValue) -> str:
    if raw is None:
        return f"{_DEFAULT_PROBE_TIMEOUT_SECONDS}s"
    if isinstance(raw, bool) or not isinstance(raw, (int, float)):
        raise RPCError("invalid_request", "invalid probe_timeout")
    if raw < 1 or raw > 600:
        raise RPCError("invalid_request", "invalid probe_timeout")
    return f"{int(raw)}s" if float(raw).is_integer() else f"{raw:g}s"


def resolve_platform_target(
    system: str | None = None, machine: str | None = None
) -> tuple[str, str]:
    raw_os = (system or platform.system()).strip().lower()
    raw_arch = (machine or platform.machine()).strip().lower()
    os_name = {"darwin": "darwin", "linux": "linux", "windows": "windows"}.get(raw_os, raw_os)
    arch_map = {
        "arm64": "arm64",
        "aarch64": "arm64",
        "amd64": "amd64",
        "x86_64": "amd64",
        "x64": "amd64",
    }
    arch_name = arch_map.get(raw_arch, raw_arch)
    if (os_name, arch_name) not in SUPPORTED_TARGETS:
        raise RPCError("unsupported_platform", f"unsupported platform: {os_name}/{arch_name}")
    return os_name, arch_name


def official_asset_name(version: str, target_os: str, target_arch: str) -> str:
    suffix = ".exe" if target_os == "windows" else ""
    return f"inferyardd-v{version}-{target_os}-{target_arch}{suffix}"


def official_release_urls(version: str, asset_name: str) -> tuple[str, str]:
    base = f"{RELEASE_BASE_URL}/v{version}"
    return f"{base}/SHA256SUMS", f"{base}/{asset_name}"


def _has_control_chars(value: str) -> bool:
    return any(ord(ch) < 32 or ord(ch) == 127 for ch in value)


def validate_trusted_download_url(url: str) -> str:
    if not isinstance(url, str) or not url or _has_control_chars(url):
        raise RPCError("untrusted_download_host", "invalid download URL")
    parsed = urlsplit(url)
    host = (parsed.hostname or "").lower().rstrip(".")
    has_userinfo = (
        parsed.username is not None or parsed.password is not None or "@" in parsed.netloc
    )
    if parsed.scheme.lower() != "https" or has_userinfo or host not in TRUSTED_DOWNLOAD_HOSTS:
        raise RPCError("untrusted_download_host", f"untrusted download host: {host or '<empty>'}")
    return url


class _TrustedRedirectHandler(urllib.request.HTTPRedirectHandler):
    def http_error_302(
        self, req: urllib.request.Request, fp: IO[bytes], code: int, msg: str, headers: Message
    ) -> IO[bytes] | None:
        location = headers.get("location") or headers.get("uri")
        if location:
            validate_trusted_download_url(urljoin(req.full_url, location))
        return super().http_error_302(req, fp, code, msg, headers)

    http_error_301 = http_error_303 = http_error_307 = http_error_308 = http_error_302

    def redirect_request(
        self,
        req: urllib.request.Request,
        fp: IO[bytes],
        code: int,
        msg: str,
        headers: Message,
        newurl: str,
    ) -> urllib.request.Request | None:
        resolved = urljoin(req.full_url, newurl)
        validate_trusted_download_url(resolved)
        return super().redirect_request(req, fp, code, msg, headers, resolved)


def fetch_trusted_bytes(
    url: str,
    *,
    proxy: str | None = None,
    timeout: float = 120.0,
    https_handler: urllib.request.BaseHandler | None = None,
) -> bytes:
    validate_trusted_download_url(url)
    effective_proxy = (
        proxy
        if proxy is not None
        else (None if https_handler is not None else resolve_effective_proxy_origin(None))
    )
    handlers: list[urllib.request.BaseHandler] = [_TrustedRedirectHandler()]
    if https_handler is not None:
        handlers.append(https_handler)
    proxies = {"http": effective_proxy, "https": effective_proxy} if effective_proxy else {}
    handlers.append(urllib.request.ProxyHandler(proxies))
    opener = urllib.request.build_opener(*handlers)
    request = urllib.request.Request(url, headers={"User-Agent": f"inferyard/{__version__}"})
    try:
        with opener.open(request, timeout=timeout) as response:
            validate_trusted_download_url(str(response.geturl()))
            data = response.read(_MAX_BINARY_BYTES + 1)
    except RPCError:
        raise
    except (urllib.error.URLError, TimeoutError, OSError) as exc:
        detail = sanitize_text(str(exc), limit=256, single_line=True) or type(exc).__name__
        raise RPCError("runtime_download_failed", detail) from exc
    if len(data) > _MAX_BINARY_BYTES:
        raise RPCError("runtime_download_failed", "downloaded runtime exceeds maximum allowed size")
    return data


def parse_sha256sums(raw: bytes, asset_name: str) -> str:
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise RPCError("runtime_checksum_invalid", "SHA256SUMS is not valid UTF-8") from exc
    found: str | None = None
    for line in text.splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        match = _SHA256_LINE_RE.fullmatch(stripped)
        if match is None:
            continue
        digest, name = match.group(1).lower(), match.group(2)
        normalized_name = name[2:] if name.startswith("./") else name
        if normalized_name != asset_name:
            continue
        if found is not None and found != digest:
            raise RPCError(
                "runtime_checksum_invalid", f"conflicting checksum entries for {asset_name}"
            )
        found = digest
    if found is None:
        raise RPCError("runtime_checksum_missing", f"checksum missing for {asset_name}")
    return found
