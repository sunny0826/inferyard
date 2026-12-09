"""Read-only loopback service discovery with short bounded HTTP probes."""

from __future__ import annotations

import re
from collections.abc import Mapping, Sequence

import httpx

from inferyard.application.types import CommandRequest, CommandResult
from inferyard.contracts.json_digest import JSONRecord
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError
from inferyard.platforms.service_discovery import (
    DiscoveryError,
    ListenerEndpoint,
    ListenerProcess,
    collect_listeners,
)

_HEALTH_MAX_BYTES = 16 * 1024
_MODELS_MAX_BYTES = 1024 * 1024
_EXCLUDED_LOCAL_SERVICE_NAMES = ("magpie",)
_EXCLUDED_LOCAL_BUNDLE_PARTS = frozenset({"magpie.app"})
_EXCLUDED_LOCAL_PATH_PAIRS = frozenset({(".cache", "magpie"), ("application support", "magpie")})
_PATH_SPLIT_RE = re.compile(r"[/\\]+")


def is_excluded_local_service(process_name: str | None, executable: str | None = None) -> bool:
    """Return True for non-inference local apps (such as Magpie) excluded from discovery."""
    stem = (process_name or "").strip().casefold().removesuffix(".exe")
    if any(
        stem == name or stem.startswith((f"{name}-", f"{name}_", f"{name} "))
        for name in _EXCLUDED_LOCAL_SERVICE_NAMES
    ):
        return True
    if not executable:
        return False
    parts = [part.casefold() for part in _PATH_SPLIT_RE.split(executable.strip()) if part]
    if any(part in _EXCLUDED_LOCAL_BUNDLE_PARTS for part in parts):
        return True
    return any(
        (parts[idx], parts[idx + 1]) in _EXCLUDED_LOCAL_PATH_PAIRS
        for idx in range(len(parts) - 1)
    )


def _strata_health_metadata(raw: bytes) -> JSONRecord | None:
    if not raw or not raw.strip():
        return None
    try:
        value = strict_json_loads(raw.decode("utf-8"))
    except (ContractError, ValueError, UnicodeError):
        return None
    if not isinstance(value, dict) or ("loaded" not in value and "max_context" not in value):
        return None
    loaded = value.get("loaded")
    max_context = value.get("max_context")
    return {
        "loaded": loaded if type(loaded) is bool else None,
        "max_context": max_context if type(max_context) is int and max_context > 0 else None,
    }


def _read_bounded(response: httpx.Response, limit: int) -> tuple[bytes | None, bool]:
    payload = bytearray()
    for chunk in response.iter_bytes():
        payload.extend(chunk)
        if len(payload) > limit:
            return None, True
    return bytes(payload), False


def _parse_models_payload(raw: bytes) -> tuple[list[str] | None, str | None]:
    try:
        value = strict_json_loads(raw.decode("utf-8"))
    except (ContractError, ValueError, UnicodeError):
        return None, "models_invalid_response"
    if not isinstance(value, dict) or not isinstance(value.get("data"), list):
        return None, "models_invalid_response"
    entries = value["data"]
    if not entries:
        return None, "models_empty"
    if any(
        not isinstance(item, dict) or not isinstance(item.get("id"), str) or not item["id"].strip()
        for item in entries
    ):
        return None, "models_invalid_response"
    return list(dict.fromkeys(item["id"] for item in entries)), None


def _get_health(client: httpx.Client, url: str) -> tuple[str | None, JSONRecord | None, str | None]:
    try:
        client.cookies.clear()
        with client.stream("GET", url) as response:
            category = f"{response.status_code // 100}xx"
            if category != "2xx":
                return category, None, None
            raw, oversized = _read_bounded(response, _HEALTH_MAX_BYTES)
            meta = None if oversized or raw is None else _strata_health_metadata(raw)
            return category, meta, None
    except httpx.TimeoutException:
        return None, None, "health_timeout"
    except httpx.HTTPError:
        return None, None, "health_unreachable"


def _get_models(client: httpx.Client, url: str) -> tuple[str | None, list[str] | None, str | None]:
    try:
        client.cookies.clear()
        with client.stream("GET", url) as response:
            category = f"{response.status_code // 100}xx"
            if category != "2xx":
                return category, None, f"models_http_{category}"
            raw, oversized = _read_bounded(response, _MODELS_MAX_BYTES)
            if oversized or raw is None:
                return category, None, "models_response_too_large"
            models, reason = _parse_models_payload(raw)
            return category, models, reason
    except httpx.TimeoutException:
        return None, None, "models_timeout"
    except httpx.HTTPError:
        return None, None, "models_unreachable"


def _port_owners(processes: Sequence[ListenerProcess]) -> dict[int, set[int]]:
    owners: dict[int, set[int]] = {}
    for process in processes:
        for _, port in process["listeners"]:
            owners.setdefault(port, set()).add(process["pid"])
    return owners


def _probe_endpoint(client: httpx.Client, url: str, *, ambiguous_listener: bool) -> JSONRecord:
    health, health_meta, health_reason = _get_health(client, url + "/health")
    _, models, reason = _get_models(client, url + "/v1/models")
    entry: JSONRecord = {
        "url": url,
        "health": health,
        "models": models,
        "reason": reason or health_reason,
        "ambiguous_listener": ambiguous_listener,
    }
    if health_meta:
        entry.update(health_meta)
    return entry


def _probe_process_endpoints(
    client: httpx.Client,
    listeners: Sequence[ListenerEndpoint],
    owners: Mapping[int, set[int]],
    probes: dict[str, JSONRecord],
) -> list[JSONRecord]:
    endpoints: list[JSONRecord] = []
    for host, port in listeners:
        url = f"http://{f'[{host}]' if ':' in host else host}:{port}"
        if url not in probes:
            probes[url] = _probe_endpoint(client, url, ambiguous_listener=len(owners[port]) > 1)
        endpoints.append(dict(probes[url]))
    return endpoints


def _probe_processes(
    processes: Sequence[ListenerProcess], owners: Mapping[int, set[int]]
) -> list[JSONRecord]:
    if not processes:
        return []
    probes: dict[str, JSONRecord] = {}
    services: list[JSONRecord] = []
    with httpx.Client(timeout=2.0, trust_env=False, follow_redirects=False) as client:
        for process in sorted(processes, key=lambda item: item["pid"]):
            endpoints = _probe_process_endpoints(client, process["listeners"], owners, probes)
            public: JSONRecord = {"pid": process["pid"], "endpoints": endpoints}
            if "process_name" in process:
                public["process_name"] = process["process_name"]
            if "process_start_ticks" in process:
                public["process_start_ticks"] = process["process_start_ticks"]
            services.append(public)
    return services


def execute(request: CommandRequest) -> tuple[int, CommandResult]:
    details: JSONRecord = {"services": [], "model_requests_sent": 0}
    try:
        processes, limitations = collect_listeners()
        owners = _port_owners(processes)
        visible = [
            process
            for process in processes
            if not is_excluded_local_service(process.get("process_name"), process.get("executable"))
        ]
        details["services"] = _probe_processes(visible, owners)
        return (3 if limitations else 0), CommandResult(
            request.command,
            "partial" if limitations else "discovered",
            "incomplete" if limitations else "complete",
            limitations=tuple(sorted(limitations)),
            details=details,
        )
    except DiscoveryError as exc:
        return 4, CommandResult(request.command, "error", limitations=(str(exc),), details=details)
    except (OSError, httpx.HTTPError, RuntimeError, ValueError):
        return 4, CommandResult(
            request.command, "error", limitations=("service_discovery_error",), details=details
        )
