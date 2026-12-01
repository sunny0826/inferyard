"""System HTTP(S) proxy auto-detection with WinINET parsing and loopback liveness check."""

from __future__ import annotations

from collections.abc import Callable, Mapping
import os
import socket
from urllib.parse import urlsplit

from inferyard.provisioning.preparation_io import PreparationError

_INTERNET_SETTINGS_KEY = r"Software\Microsoft\Windows\CurrentVersion\Internet Settings"
_ENV_PROXY_KEYS = (
    "HTTPS_PROXY",
    "https_proxy",
    "HTTP_PROXY",
    "http_proxy",
    "ALL_PROXY",
    "all_proxy",
)
_LOOPBACK_HOSTS = frozenset({"127.0.0.1", "localhost", "::1"})


def normalize_candidate_proxy_origin(
    raw: str | None,
    validator: Callable[[str | None], str | None],
) -> str | None:
    """Normalize an unvalidated system/env proxy string or return None when unsupported."""
    if not isinstance(raw, str):
        return None
    trimmed = raw.strip()
    if not trimmed:
        return None
    if "://" not in trimmed:
        trimmed = f"http://{trimmed}"
    trimmed = trimmed.rstrip("/")
    try:
        return validator(trimmed)
    except PreparationError:
        return None


def parse_windows_proxy_server(
    raw: str | None,
    validator: Callable[[str | None], str | None],
) -> str | None:
    """Parse a WinINET ProxyServer registry value into a validated http(s) proxy origin."""
    if not isinstance(raw, str):
        return None
    text = raw.strip()
    if not text:
        return None
    by_proto: dict[str, str] = {}
    bare_candidate: str | None = None
    for part in text.split(";"):
        entry = part.strip()
        if not entry:
            continue
        eq_pos = entry.find("=")
        scheme_pos = entry.find("://")
        if eq_pos > 0 and (scheme_pos == -1 or eq_pos < scheme_pos):
            proto = entry[:eq_pos].strip().lower()
            value = entry[eq_pos + 1 :].strip()
            if proto and value and proto not in by_proto:
                by_proto[proto] = value
        elif bare_candidate is None:
            bare_candidate = entry
    chosen = by_proto.get("https") or by_proto.get("http") or bare_candidate
    return normalize_candidate_proxy_origin(chosen, validator)


def read_windows_registry_proxy(
    validator: Callable[[str | None], str | None],
) -> str | None:
    """Read enabled WinINET user proxy from Windows Registry when running on Windows."""
    if os.name != "nt":
        return None
    try:
        import winreg
    except ImportError:
        return None
    try:
        with winreg.OpenKey(
            winreg.HKEY_CURRENT_USER,
            _INTERNET_SETTINGS_KEY,
            0,
            winreg.KEY_QUERY_VALUE,
        ) as key:
            enabled_raw, _ = winreg.QueryValueEx(key, "ProxyEnable")
            enabled = int(enabled_raw) if isinstance(enabled_raw, (int, str)) else 0
            if enabled == 0:
                return None
            server_raw, _ = winreg.QueryValueEx(key, "ProxyServer")
    except (OSError, ValueError, TypeError):
        return None
    if not isinstance(server_raw, str):
        return None
    return parse_windows_proxy_server(server_raw, validator)


def read_env_proxy(
    validator: Callable[[str | None], str | None],
    environ: Mapping[str, str] | None = None,
) -> str | None:
    """Read the first supported HTTP(S) proxy origin from environment variables."""
    env = os.environ if environ is None else environ
    for key in _ENV_PROXY_KEYS:
        raw = env.get(key)
        if not raw:
            continue
        normalized = normalize_candidate_proxy_origin(raw, validator)
        if normalized is not None:
            return normalized
    return None


def is_proxy_reachable(proxy_origin: str, *, timeout: float = 0.15) -> bool:
    """Verify loopback system proxies are listening so stale entries do not break downloads."""
    parsed = urlsplit(proxy_origin)
    host = (parsed.hostname or "").lower()
    if host not in _LOOPBACK_HOSTS:
        return True
    port = parsed.port or (443 if parsed.scheme.lower() == "https" else 80)
    try:
        with socket.create_connection((host, port), timeout=timeout):
            return True
    except OSError:
        return False


def detect_system_proxy_origin(
    validator: Callable[[str | None], str | None],
    *,
    environ: Mapping[str, str] | None = None,
    windows_reader: Callable[[Callable[[str | None], str | None]], str | None] | None = None,
    reachability_probe: Callable[[str], bool] = is_proxy_reachable,
) -> str | None:
    """Auto-detect a live, validated HTTP(S) proxy from environment or Windows Registry."""
    env = os.environ if environ is None else environ
    if env.get("INFERYARD_NO_SYSTEM_PROXY", "").strip().lower() in ("1", "true", "yes"):
        return None
    env_candidate = read_env_proxy(validator, env)
    if env_candidate is not None and reachability_probe(env_candidate):
        return env_candidate
    reader = read_windows_registry_proxy if windows_reader is None else windows_reader
    win_candidate = reader(validator)
    if win_candidate is not None and reachability_probe(win_candidate):
        return win_candidate
    return None
