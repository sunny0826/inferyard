"""System HTTP(S) proxy auto-detection, NO_PROXY mounts, and subprocess env helpers."""

from __future__ import annotations

from collections.abc import Callable, Mapping, MutableMapping
from dataclasses import dataclass
import ipaddress
import os
import socket
import subprocess
import sys
import threading
import time
from urllib.parse import urlsplit

from inferyard.provisioning.preparation_io import PreparationError

_INTERNET_SETTINGS_KEY = r"Software\Microsoft\Windows\CurrentVersion\Internet Settings"
_ENV_PROXY_KEYS = ("HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy")
_PROXY_ENV_NAMES_LOWER = frozenset({"http_proxy", "https_proxy", "all_proxy"})
_LOOPBACK_HOSTS = frozenset({"127.0.0.1", "localhost", "::1"})
_DARWIN_SCUTIL_CACHE_TTL = 5.0
_darwin_scutil_lock = threading.Lock()
_darwin_scutil_cached_raw: str | None = None
_darwin_scutil_cached_until: float = 0.0


def normalize_candidate_proxy_origin(
    raw: str | None, validator: Callable[[str | None], str | None]
) -> str | None:
    """Normalize an unvalidated system/env proxy string or return None when unsupported."""
    if not isinstance(raw, str) or not (trimmed := raw.strip()):
        return None
    if "://" not in trimmed:
        trimmed = f"http://{trimmed}"
    try:
        return validator(trimmed.rstrip("/"))
    except PreparationError:
        return None


def parse_windows_proxy_server(
    raw: str | None, validator: Callable[[str | None], str | None]
) -> str | None:
    """Parse a WinINET ProxyServer registry value into a validated http(s) proxy origin."""
    if not isinstance(raw, str) or not (text := raw.strip()):
        return None
    by_proto: dict[str, str] = {}
    bare_candidate: str | None = None
    for part in text.split(";"):
        if not (entry := part.strip()):
            continue
        eq_pos, scheme_pos = entry.find("="), entry.find("://")
        if eq_pos > 0 and (scheme_pos == -1 or eq_pos < scheme_pos):
            proto, value = entry[:eq_pos].strip().lower(), entry[eq_pos + 1 :].strip()
            if proto and value and proto not in by_proto:
                by_proto[proto] = value
        elif bare_candidate is None:
            bare_candidate = entry
    return normalize_candidate_proxy_origin(
        by_proto.get("https") or by_proto.get("http") or bare_candidate, validator
    )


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
            winreg.HKEY_CURRENT_USER, _INTERNET_SETTINGS_KEY, 0, winreg.KEY_QUERY_VALUE
        ) as key:
            enabled_raw, _ = winreg.QueryValueEx(key, "ProxyEnable")
            if (int(enabled_raw) if isinstance(enabled_raw, (int, str)) else 0) == 0:
                return False, None, None
            vals: list[str | None] = []
            for name in ("ProxyServer", "ProxyOverride"):
                try:
                    val, _ = winreg.QueryValueEx(key, name)
                    vals.append(val if isinstance(val, str) else None)
                except OSError:
                    vals.append(None)
            return True, vals[0], vals[1]
    except (OSError, ValueError, TypeError):
        return False, None, None


def read_windows_registry_proxy(validator: Callable[[str | None], str | None]) -> str | None:
    """Read enabled WinINET user proxy from Windows Registry when running on Windows."""
    enabled, server_raw, _ = _query_windows_internet_settings()
    return parse_windows_proxy_server(server_raw, validator) if (enabled and server_raw) else None


def read_windows_proxy_override() -> str | None:
    """Read WinINET ProxyOverride bypass list when Windows user proxy is enabled."""
    enabled, _, override_raw = _query_windows_internet_settings()
    return override_raw if enabled else None


def _format_proxy_host_port(
    host: str | None, port: str | None, validator: Callable[[str | None], str | None]
) -> str | None:
    h = host.strip() if isinstance(host, str) else ""
    p = port.strip() if isinstance(port, str) else ""
    if not h:
        return None
    if "://" in h:
        return normalize_candidate_proxy_origin(h, validator)
    bare = h.strip("[]")
    if p and p != "0":
        candidate = f"[{bare}]:{p}" if ":" in bare else f"{bare}:{p}"
        return normalize_candidate_proxy_origin(candidate, validator)
    candidate = f"[{bare}]" if ":" in bare else bare
    return normalize_candidate_proxy_origin(candidate, validator)


def _parse_darwin_kv_line(
    trimmed: str, depth: int, exceptions_depth: int, fields: dict[str, str], bypass: list[str]
) -> int:
    if ":" not in trimmed:
        return exceptions_depth
    key, val = trimmed.split(":", 1)
    k, v = key.strip(), val.strip()
    if trimmed.endswith("{"):
        return depth + 1 if (depth == 1 and k == "ExceptionsList") else exceptions_depth
    if depth == 1 and k and v:
        fields[k] = v
    elif depth == exceptions_depth and v:
        bypass.append(v)
    return exceptions_depth


def _parse_darwin_scutil_fields(raw: str | None) -> tuple[dict[str, str], list[str]]:
    if not isinstance(raw, str) or not raw.strip():
        return {}, []
    fields: dict[str, str] = {}
    bypass: list[str] = []
    depth, exceptions_depth = 0, 0
    for line in raw.splitlines():
        trimmed = line.strip()
        if not trimmed:
            continue
        if trimmed.startswith("}"):
            if depth == exceptions_depth:
                exceptions_depth = 0
            depth = max(0, depth - 1)
            continue
        exceptions_depth = _parse_darwin_kv_line(trimmed, depth, exceptions_depth, fields, bypass)
        if trimmed.endswith("{"):
            depth += 1
    return fields, bypass


def parse_darwin_scutil_proxy(
    raw: str | None, validator: Callable[[str | None], str | None]
) -> tuple[str | None, list[str]]:
    """Parse macOS `scutil --proxy` output into (proxy_origin, bypass_tokens)."""
    fields, bypass = _parse_darwin_scutil_fields(raw)
    origin: str | None = None
    if fields.get("HTTPSEnable") == "1":
        origin = _format_proxy_host_port(fields.get("HTTPSProxy"), fields.get("HTTPSPort"), validator)
    if origin is None and fields.get("HTTPEnable") == "1":
        origin = _format_proxy_host_port(fields.get("HTTPProxy"), fields.get("HTTPPort"), validator)
    if origin is None:
        return None, []
    return origin, bypass


def _query_darwin_scutil_proxy() -> str | None:
    if sys.platform != "darwin":
        return None
    global _darwin_scutil_cached_raw, _darwin_scutil_cached_until
    now = time.monotonic()
    with _darwin_scutil_lock:
        if _darwin_scutil_cached_until > now:
            return _darwin_scutil_cached_raw
    raw: str | None = None
    try:
        completed = subprocess.run(
            ["/usr/sbin/scutil", "--proxy"],
            stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=1.0, check=False,
        )
        if completed.returncode == 0:
            raw = completed.stdout
    except (OSError, subprocess.SubprocessError):
        raw = None
    with _darwin_scutil_lock:
        _darwin_scutil_cached_raw = raw
        _darwin_scutil_cached_until = time.monotonic() + _DARWIN_SCUTIL_CACHE_TTL
    return raw


def read_darwin_scutil_proxy(validator: Callable[[str | None], str | None]) -> str | None:
    """Read enabled macOS HTTP(S) system proxy via `scutil --proxy`."""
    origin, _ = parse_darwin_scutil_proxy(_query_darwin_scutil_proxy(), validator)
    return origin


def read_darwin_proxy_exceptions() -> list[str]:
    """Read macOS `scutil --proxy` ExceptionsList when an HTTP(S) proxy is enabled."""
    fields, bypass = _parse_darwin_scutil_fields(_query_darwin_scutil_proxy())
    if fields.get("HTTPSEnable") == "1" or fields.get("HTTPEnable") == "1":
        return bypass
    return []


def read_env_proxy(
    validator: Callable[[str | None], str | None], environ: Mapping[str, str] | None = None
) -> str | None:
    """Read the first supported HTTP(S) proxy origin from environment variables."""
    env = os.environ if environ is None else environ
    for key in _ENV_PROXY_KEYS:
        if (raw := env.get(key)) and (norm := normalize_candidate_proxy_origin(raw, validator)) is not None:
            return norm
    return None


def _no_proxy_tokens(
    environ: Mapping[str, str] | None = None,
    windows_override: str | None = None,
    darwin_exceptions: list[str] | None = None,
) -> list[str]:
    env = os.environ if environ is None else environ
    raw_env = env.get("NO_PROXY") or env.get("no_proxy") or ""
    tokens = [item.strip() for item in raw_env.split(",") if item.strip()]
    if windows_override:
        tokens.extend(item.strip() for item in windows_override.split(";") if item.strip())
    if darwin_exceptions:
        tokens.extend(item.strip() for item in darwin_exceptions if item.strip())
    return tokens


def _expand_port_patterns(pattern_host: str, port_part: str) -> tuple[str, ...]:
    if not port_part:
        return (f"all://{pattern_host}",)
    if port_part == "443":
        return (f"all://{pattern_host}:443", f"https://{pattern_host}")
    if port_part == "80":
        return (f"all://{pattern_host}:80", f"http://{pattern_host}")
    return (f"all://{pattern_host}:{port_part}",)


def _valid_port(port: str) -> bool:
    return port.isdigit() and 1 <= int(port) <= 65535


def _is_ipv4_or_localhost(host_lower: str) -> bool:
    if host_lower == "localhost":
        return True
    try:
        ipaddress.IPv4Address(host_lower)
        return True
    except ValueError:
        return False


def _bracketed_ipv6_mount_patterns(token: str) -> tuple[str, ...]:
    end = token.find("]")
    if end <= 1 or "%" in (inner := token[1:end]):
        return ()
    try:
        ipaddress.IPv6Address(inner)
    except ValueError:
        return ()
    host_lit, rest = token[: end + 1].lower(), token[end + 1 :]
    if not rest:
        return (f"all://{host_lit}",)
    if rest.startswith(":") and _valid_port(rest[1:]):
        return _expand_port_patterns(host_lit, rest[1:])
    return ()


def _normalize_mount_host(host_lower: str, *, exact_bare_host: bool = False) -> str | None:
    if _is_ipv4_or_localhost(host_lower):
        return host_lower
    if host_lower.startswith("*."):
        sub = host_lower[2:]
        return host_lower if (sub and "*" not in sub) else None
    if "*" in host_lower:
        return None
    if host_lower.startswith("."):
        sub = host_lower[1:]
        return f"*.{sub}" if (sub and not sub.startswith(".")) else None
    return host_lower if exact_bare_host else f"*{host_lower}"


def _is_safe_mount_token(token: str) -> bool:
    return token.isascii() and not any(ord(ch) <= 32 or ord(ch) == 127 or ch in "/?#@" for ch in token)


def _bare_ipv6_mount_patterns(token: str) -> tuple[str, ...]:
    try:
        ipaddress.IPv6Address(token)
        return (f"all://[{token.lower()}]",)
    except ValueError:
        return ()


def _token_to_mount_patterns(token: str, *, exact_bare_host: bool = False) -> tuple[str, ...]:
    if not _is_safe_mount_token(token):
        return ()
    if token.startswith("["):
        return _bracketed_ipv6_mount_patterns(token)
    if token.count(":") > 1:
        return _bare_ipv6_mount_patterns(token)
    host_part, sep, port_part = token.partition(":")
    if (sep and not _valid_port(port_part)) or not (host_lower := host_part.lower()):
        return ()
    pattern_host = _normalize_mount_host(host_lower, exact_bare_host=exact_bare_host)
    return _expand_port_patterns(pattern_host, port_part if sep else "") if pattern_host is not None else ()


def _append_mount_tokens(
    mounts: dict[str, None], tokens: list[str], *, exact_bare_host: bool = False
) -> bool:
    for token in tokens:
        if token == "*":
            return True
        if token.lower() == "<local>":
            for host in ("localhost", "127.0.0.1", "[::1]"):
                mounts[f"all://{host}"] = None
            continue
        for pattern in _token_to_mount_patterns(token, exact_bare_host=exact_bare_host):
            mounts[pattern] = None
    return False


def parse_no_proxy_mounts(
    environ: Mapping[str, str] | None = None, *,
    windows_override_reader: Callable[[], str | None] = read_windows_proxy_override,
    darwin_exceptions_reader: Callable[[], list[str]] = read_darwin_proxy_exceptions,
) -> tuple[bool, dict[str, None]]:
    """Return (bypass_all, httpx_mounts) from NO_PROXY, Windows ProxyOverride, and macOS ExceptionsList."""
    env = os.environ if environ is None else environ
    if env.get("INFERYARD_NO_SYSTEM_PROXY", "").strip().lower() in ("1", "true", "yes"):
        return False, {}
    mounts: dict[str, None] = {}
    env_and_win = _no_proxy_tokens(env, windows_override_reader(), None)
    if _append_mount_tokens(mounts, env_and_win):
        return True, {}
    if _append_mount_tokens(mounts, darwin_exceptions_reader(), exact_bare_host=True):
        return True, {}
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
    validator: Callable[[str | None], str | None], *, environ: Mapping[str, str] | None = None,
    windows_reader: Callable[[Callable[[str | None], str | None]], str | None] | None = None,
    darwin_reader: Callable[[Callable[[str | None], str | None]], str | None] | None = None,
    reachability_probe: Callable[[str], bool] = is_proxy_reachable,
) -> str | None:
    """Auto-detect a live, validated HTTP(S) proxy from env, Windows Registry, or macOS scutil."""
    env = os.environ if environ is None else environ
    if env.get("INFERYARD_NO_SYSTEM_PROXY", "").strip().lower() in ("1", "true", "yes") or "*" in _no_proxy_tokens(env, None):
        return None
    win_reader = read_windows_registry_proxy if windows_reader is None else windows_reader
    mac_reader = read_darwin_scutil_proxy if darwin_reader is None else darwin_reader
    for probe in (
        lambda: read_env_proxy(validator, env),
        lambda: win_reader(validator),
        lambda: mac_reader(validator),
    ):
        candidate = probe()
        if candidate is not None and reachability_probe(candidate):
            return candidate
    return None


@dataclass(frozen=True, slots=True)
class HostBypassRules:
    """IP CIDR networks and trailing-wildcard prefixes (e.g. `192.168.*`) bypassed from proxy."""

    networks: tuple[ipaddress.IPv4Network | ipaddress.IPv6Network, ...] = ()
    prefixes: tuple[str, ...] = ()

    def matches(self, host: str) -> bool:
        if not self.networks and not self.prefixes:
            return False
        lower = host.strip().lower().strip("[]")
        if not lower:
            return False
        if any(lower.startswith(prefix) for prefix in self.prefixes):
            return True
        if not self.networks:
            return False
        try:
            addr = ipaddress.ip_address(lower)
        except ValueError:
            return False
        return any(addr in network for network in self.networks)


def _extract_host_bypass_rules(tokens: list[str]) -> HostBypassRules:
    networks: list[ipaddress.IPv4Network | ipaddress.IPv6Network] = []
    prefixes: list[str] = []
    for raw in tokens:
        token = raw.strip().lower()
        if not token or token == "*":
            continue
        if "/" in token:
            try:
                networks.append(ipaddress.ip_network(token, strict=False))
            except ValueError:
                pass
            continue
        if token.endswith(".*") and "*" not in token[:-1]:
            prefix = token[:-1]
            if prefix and prefix not in prefixes:
                prefixes.append(prefix)
    return HostBypassRules(tuple(networks), tuple(prefixes))


def _resolve_os_proxy_with_mounts(
    validator: Callable[[str | None], str | None],
    env_tokens: list[str],
    env_mounts: dict[str, None],
    reachability_probe: Callable[[str], bool],
) -> tuple[str | None, dict[str, None], HostBypassRules]:
    win_proxy = read_windows_registry_proxy(validator)
    if win_proxy is not None and reachability_probe(win_proxy):
        mounts = dict(env_mounts)
        win_override = read_windows_proxy_override()
        win_tokens = [item.strip() for item in win_override.split(";") if item.strip()] if win_override else []
        if _append_mount_tokens(mounts, win_tokens):
            return None, {}, HostBypassRules()
        return win_proxy, mounts, _extract_host_bypass_rules([*env_tokens, *win_tokens])
    mac_proxy, mac_exceptions = parse_darwin_scutil_proxy(_query_darwin_scutil_proxy(), validator)
    if mac_proxy is not None and reachability_probe(mac_proxy):
        mounts = dict(env_mounts)
        if _append_mount_tokens(mounts, mac_exceptions, exact_bare_host=True):
            return None, {}, HostBypassRules()
        return mac_proxy, mounts, _extract_host_bypass_rules([*env_tokens, *mac_exceptions])
    return None, {}, HostBypassRules()


def resolve_system_proxy_config(
    validator: Callable[[str | None], str | None], *,
    environ: Mapping[str, str] | None = None,
    reachability_probe: Callable[[str], bool] = is_proxy_reachable,
) -> tuple[str | None, dict[str, None], HostBypassRules]:
    """Select the active proxy source and attach only its matching bypass mounts and CIDR rules."""
    env = os.environ if environ is None else environ
    if env.get("INFERYARD_NO_SYSTEM_PROXY", "").strip().lower() in ("1", "true", "yes"):
        return None, {}, HostBypassRules()
    env_tokens = _no_proxy_tokens(env, None, None)
    env_mounts: dict[str, None] = {}
    if _append_mount_tokens(env_mounts, env_tokens):
        return None, {}, HostBypassRules()
    env_proxy = read_env_proxy(validator, env)
    if env_proxy is not None and reachability_probe(env_proxy):
        return env_proxy, env_mounts, _extract_host_bypass_rules(env_tokens)
    return _resolve_os_proxy_with_mounts(validator, env_tokens, env_mounts, reachability_probe)


def apply_subprocess_proxy_env(env: MutableMapping[str, str], proxy_origin: str | None) -> None:
    """Strip inherited proxy env vars so dead proxies never leak, then set resolved proxy."""
    for key in [name for name in env if name.lower() in _PROXY_ENV_NAMES_LOWER]:
        del env[key]
    if isinstance(proxy_origin, str) and proxy_origin:
        env["HTTPS_PROXY"] = env["HTTP_PROXY"] = env["https_proxy"] = env["http_proxy"] = proxy_origin
