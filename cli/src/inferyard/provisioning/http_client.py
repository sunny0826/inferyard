"""Scoped HTTP client factory with explicit proxy-origin and cross-origin auth stripping."""

from __future__ import annotations

from collections.abc import Callable
from urllib.parse import urlsplit

import httpx

from inferyard.provisioning.acquire_errors import (
    classify_httpx_error,
    classify_os_error,
    failure_details,
)
from inferyard.provisioning.preparation_io import PreparationError, validate_positive_timeout
from inferyard.provisioning.system_proxy import (
    detect_system_proxy_origin,
    parse_no_proxy_mounts,
)

Origin = tuple[str, str, int | None]


def _invalid_proxy() -> PreparationError:
    return PreparationError(
        "invalid_proxy_origin",
        details=failure_details("proxy", "invalid_proxy_origin"),
    )


def validate_proxy_origin(proxy_origin: str | None) -> str | None:
    """Validate and normalize an explicit http(s) proxy origin without credentials or path."""
    if proxy_origin is None:
        return None
    if (
        not isinstance(proxy_origin, str)
        or not proxy_origin
        or not proxy_origin.isascii()
        or any(ord(ch) < 33 or ord(ch) == 127 for ch in proxy_origin)
        or "?" in proxy_origin
        or "#" in proxy_origin
    ):
        raise _invalid_proxy()
    try:
        parsed = urlsplit(proxy_origin)
        scheme = parsed.scheme.lower()
        if scheme not in ("http", "https"):
            raise ValueError
        if (
            parsed.username is not None
            or parsed.password is not None
            or "@" in parsed.netloc
            or not parsed.netloc
            or parsed.netloc.endswith(":")
            or parsed.path not in ("", "/")
            or parsed.query != ""
            or parsed.fragment != ""
        ):
            raise ValueError
        host = parsed.hostname
        if not host:
            raise ValueError
        port = parsed.port
        if port is not None and not 1 <= port <= 65535:
            raise ValueError
    except ValueError:
        raise _invalid_proxy() from None
    host_lower = host.lower()
    formatted_host = f"[{host_lower}]" if ":" in host_lower else host_lower
    netloc = f"{formatted_host}:{port}" if port is not None else formatted_host
    return f"{scheme}://{netloc}"


def origin_of(url: str | httpx.URL) -> Origin:
    """Return canonical (scheme, lowercase_host, effective_port) for one HTTP(S) URL."""
    if isinstance(url, httpx.URL):
        scheme = (url.scheme or "").lower()
        host = (url.host or "").lower()
        port = url.port
    else:
        parsed = urlsplit(url)
        scheme = parsed.scheme.lower()
        host = (parsed.hostname or "").lower()
        port = parsed.port
    if port is None:
        if scheme == "http":
            port = 80
        elif scheme == "https":
            port = 443
    return scheme, host, port


def _strip_cross_origin_auth(allowed_origin: Origin) -> Callable[[httpx.Request], None]:
    def _hook(request: httpx.Request) -> None:
        if origin_of(request.url) != allowed_origin:
            for key in [name for name in request.headers if name.lower() == "authorization"]:
                del request.headers[key]

    return _hook


def build_http_timeout(
    seconds: int | float | httpx.Timeout, *, error_reason: str = "invalid_input"
) -> httpx.Timeout:
    if isinstance(seconds, httpx.Timeout):
        return seconds
    return httpx.Timeout(validate_positive_timeout(seconds, reason=error_reason))


def _default_timeout(seconds: int | float | httpx.Timeout) -> httpx.Timeout:
    return build_http_timeout(seconds, error_reason="invalid_input")


def proxy_env_dict(proxy_origin: str | None) -> dict[str, str]:
    """Build HTTP(S) proxy env vars for a child process from an explicit validated proxy origin."""
    if not proxy_origin:
        return {}
    validated = validate_proxy_origin(proxy_origin)
    assert validated is not None
    return {key: validated for key in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy")}


def resolve_effective_proxy_origin(proxy_origin: str | None) -> str | None:
    """Validate an explicit proxy_origin, or auto-detect a live system HTTP(S) proxy."""
    if proxy_origin is not None:
        return validate_proxy_origin(proxy_origin)
    return detect_system_proxy_origin(validate_proxy_origin)


def run_with_http_client(
    timeout_seconds,
    client,
    action,
    *,
    proxy_origin: str | None = None,
    auth_origin: Origin | str | httpx.URL | None = None,
    timeout_factory: Callable[[int | float], httpx.Timeout] | None = None,
    http_error_reason: str = "engine_acquire_incomplete",
    http_error_stage: str = "download_body",
    handle_os_error: bool = True,
):
    validate_proxy_origin(proxy_origin)
    try:
        if client is not None:
            return action(client)
        with open_http_client(
            timeout_seconds,
            proxy_origin=proxy_origin,
            auth_origin=auth_origin,
            timeout_factory=timeout_factory,
        ) as owned:
            return action(owned)
    except PreparationError:
        raise
    except httpx.HTTPError as exc:
        raise PreparationError(
            http_error_reason,
            details=failure_details(http_error_stage, classify_httpx_error(exc)),
        ) from None
    except OSError as exc:
        if not handle_os_error:
            raise
        raise PreparationError(
            "io_error",
            4,
            details=failure_details("disk_write", classify_os_error(exc)),
        ) from None


def open_http_client(
    timeout_seconds: int | float | httpx.Timeout,
    *,
    proxy_origin: str | None = None,
    auth_origin: Origin | str | httpx.URL | None = None,
    timeout_factory: Callable[[int | float], httpx.Timeout] | None = None,
    transport: httpx.BaseTransport | None = None,
) -> httpx.Client:
    """Build an httpx.Client with trust_env=False, validated proxy, and auth origin hook."""
    no_proxy_mounts: dict[str, None] = {}
    if proxy_origin is not None or transport is not None:
        validated_proxy = validate_proxy_origin(proxy_origin)
    else:
        bypass_all, no_proxy_mounts = parse_no_proxy_mounts()
        validated_proxy = None if bypass_all else resolve_effective_proxy_origin(None)
    timeout = (
        timeout_factory(timeout_seconds)
        if timeout_factory is not None
        else _default_timeout(timeout_seconds)
    )
    kwargs: dict[str, object] = {
        "trust_env": False,
        "follow_redirects": True,
        "timeout": timeout,
    }
    if validated_proxy is not None:
        kwargs["proxy"] = validated_proxy
        if no_proxy_mounts:
            kwargs["mounts"] = no_proxy_mounts
    if auth_origin is not None:
        allowed = auth_origin if isinstance(auth_origin, tuple) else origin_of(auth_origin)
        kwargs["event_hooks"] = {"request": [_strip_cross_origin_auth(allowed)]}
    if transport is not None:
        kwargs["transport"] = transport
    return httpx.Client(**kwargs)
