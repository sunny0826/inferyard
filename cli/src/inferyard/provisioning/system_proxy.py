"""System HTTP(S) proxy auto-detection, NO_PROXY mounts, and subprocess env helpers."""

from __future__ import annotations

from collections.abc import Callable, Mapping, MutableMapping
import ipaddress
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
_PROXY_ENV_NAMES_LOWER = frozenset({"http_proxy", "https_proxy", "all_proxy"})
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


def _query_windows_internet_settings() -> tuple[bool, str | None, str | None]:
    """Return (enabled, proxy_server, proxy_override) from HKCU Internet Settings."""
    if os.name != "nt":
        return False, None, None
    try:
        import winreg
    except ImportError:
        return False, None, None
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
                return False, None, None
            server_raw = None
            override_raw = None
            try:
                val, _ = winreg.QueryValueEx(key, "ProxyServer")
                if isinstance(val, str):
                    server_raw = val
            except OSError:
                pass
            try:
                val, _ = winreg.QueryValueEx(key, "ProxyOverride")
                if isinstance(val, str):
                    override_raw = val
            except OSError:
                pass
            return True, server_raw, override_raw
    except (OSError, ValueError, TypeError):
        return False, None, None


def read_windows_registry_proxy(
    validator: Callable[[str | None], str | None],
) -> str | None:
    """Read enabled WinINET user proxy from Windows Registry when running on Windows."""
    enabled, server_raw, _ = _query_windows_internet_settings()
    if not enabled or not server_raw:
        return None
    return parse_windows_proxy_server(server_raw, validator)


def read_windows_proxy_override() -> str | None:
    """Read WinINET ProxyOverride bypass list when Windows user proxy is enabled."""
    enabled, _, override_raw = _query_windows_internet_settings()
    return override_raw if enabled else None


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


def _no_proxy_tokens(
    environ: Mapping[str, str] | None = None,
    windows_override: str | None = None,
) -> list[str]:
    env = os.environ if environ is None else environ
    raw_env = env.get("NO_PROXY") or env.get("no_proxy") or ""
    tokens = [item.strip() for item in raw_env.split(",") if item.strip()]
    if windows_override:
        tokens.extend(item.strip() for item in windows_override.split(";") if item.strip())
    return tokens


def _expand_port_patterns(pattern_host: str, port_part: str) -> tuple[str, ...]:
    if not port_part:
        return (f"all://{pattern_host}",)
    if port_part == "443":
        return (f"all://{pattern_host}:443", f"https://{pattern_host}")
    if port_part == "80":
        return (f"all://{pattern_host}:80", f"http://{pattern_host}")
    return (f"all://{pattern_host}:{port_part}",)


def _token_to_mount_patterns(token: str) -> tuple[str, ...]:
    if not token.isascii() or any(ord(ch) <= 32 or ord(ch) == 127 for ch in token):
        return ()
    if "/" in token or "?" in token or "#" in token or "@" in token:
        return ()
    if token.startswith("["):
        end = token.find("]")
        if end <= 1:
            return ()
        inner = token[1:end]
        if "%" in inner:
            return ()
        try:
            ipaddress.IPv6Address(inner)
        except ValueError:
            return ()
        host_lit = token[: end + 1].lower()
        rest = token[end + 1 :]
        if not rest:
            return (f"all://{host_lit}",)
        if not (rest.startswith(":") and rest[1:].isdigit() and 1 <= int(rest[1:]) <= 65535):
            return ()
        return _expand_port_patterns(host_lit, rest[1:])
    if token.count(":") > 1:
        try:
            ipaddress.IPv6Address(token)
        except ValueError:
            return ()
        return (f"all://[{token.lower()}]",)
    host_part, sep, port_part = token.partition(":")
    if sep and (not port_part.isdigit() or not (1 <= int(port_part) <= 65535)):
        return ()
    host_lower = host_part.lower()
    if not host_lower:
        return ()
    is_literal_host = host_lower == "localhost"
    if not is_literal_host:
        try:
            ipaddress.IPv4Address(host_lower)
            is_literal_host = True
        except ValueError:
            pass
    if is_literal_host or host_lower.startswith("*."):
        pattern_host = host_lower
    elif host_lower.startswith("."):
        sub = host_lower[1:]
        if not sub or sub.startswith("."):
            return ()
        pattern_host = f"*.{sub}"
    else:
        pattern_host = f"*{host_lower}"
    return _expand_port_patterns(pattern_host, port_part if sep else "")


def parse_no_proxy_mounts(
    environ: Mapping[str, str] | None = None,
    *,
    windows_override_reader: Callable[[], str | None] = read_windows_proxy_override,
) -> tuple[bool, dict[str, None]]:
    """Return (bypass_all, httpx_mounts) from NO_PROXY and Windows ProxyOverride."""
    tokens = _no_proxy_tokens(environ, windows_override_reader())
    mounts: dict[str, None] = {}
    for token in tokens:
        if token == "*":
            return True, {}
        if token.lower() == "<local>":
            mounts["all://localhost"] = None
            mounts["all://127.0.0.1"] = None
            mounts["all://[::1]"] = None
            continue
        for pattern in _token_to_mount_patterns(token):
            mounts[pattern] = None
    return False, mounts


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
    if "*" in _no_proxy_tokens(env, None):
        return None
    env_candidate = read_env_proxy(validator, env)
    if env_candidate is not None and reachability_probe(env_candidate):
        return env_candidate
    reader = read_windows_registry_proxy if windows_reader is None else windows_reader
    win_candidate = reader(validator)
    if win_candidate is not None and reachability_probe(win_candidate):
        return win_candidate
    return None


def apply_subprocess_proxy_env(
    env: MutableMapping[str, str],
    proxy_origin: str | None,
) -> None:
    """Strip inherited proxy env vars so dead proxies never leak, then set resolved proxy."""
    for key in [name for name in env if name.lower() in _PROXY_ENV_NAMES_LOWER]:
        del env[key]
    if isinstance(proxy_origin, str) and proxy_origin:
        env["HTTPS_PROXY"] = env["HTTP_PROXY"] = proxy_origin
        env["https_proxy"] = env["http_proxy"] = proxy_origin
