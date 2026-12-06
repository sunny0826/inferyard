"""Read-only loopback service discovery with short bounded HTTP probes."""

import httpx

from inferyard.application.types import CommandResult
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError
from inferyard.platforms.service_discovery import DiscoveryError, collect_listeners

_HEALTH_MAX_BYTES = 16 * 1024


def _strata_health_metadata(raw: bytes) -> dict | None:
    if not raw or not raw.strip():
        return None
    try:
        value = strict_json_loads(raw.decode("utf-8"))
    except (ContractError, ValueError, UnicodeError):
        return None
    if not isinstance(value, dict) or ("loaded" not in value and "max_context" not in value):
        return None
    return {
        "loaded": value["loaded"] if type(value.get("loaded")) is bool else None,
        "max_context": value["max_context"] if type(value.get("max_context")) is int and value["max_context"] > 0 else None,
    }


def _read_bounded(response, limit: int) -> tuple[bytes | None, bool]:
    payload = bytearray()
    for chunk in response.iter_bytes():
        payload.extend(chunk)
        if len(payload) > limit:
            return None, True
    return bytes(payload), False


def _get(client, url, *, models=False):
    try:
        client.cookies.clear()
        with client.stream("GET", url) as response:
            category = f"{response.status_code // 100}xx"
            if not models:
                if category != "2xx":
                    return category, None, None
                raw, oversized = _read_bounded(response, _HEALTH_MAX_BYTES)
                return category, None if oversized or raw is None else _strata_health_metadata(raw), None
            if category != "2xx":
                return category, None, f"models_http_{category}"
            raw, oversized = _read_bounded(response, 1024 * 1024)
            if oversized or raw is None:
                return category, None, "models_response_too_large"
            try:
                value = strict_json_loads(raw.decode("utf-8"))
            except (ContractError, ValueError, UnicodeError):
                return category, None, "models_invalid_response"
            if not isinstance(value, dict) or not isinstance(value.get("data"), list):
                return category, None, "models_invalid_response"
            entries = value["data"]
            if not entries:
                return category, None, "models_empty"
            if any(not isinstance(item, dict) or not isinstance(item.get("id"), str) or not item["id"].strip() for item in entries):
                return category, None, "models_invalid_response"
            return category, list(dict.fromkeys(item["id"] for item in entries)), None
    except httpx.TimeoutException:
        return None, None, "models_timeout" if models else "health_timeout"
    except httpx.HTTPError:
        return None, None, "models_unreachable" if models else "health_unreachable"


def execute(request):
    details = {"services": [], "model_requests_sent": 0}
    try:
        processes, limitations = collect_listeners()
        owners: dict[int, set[int]] = {}
        for process in processes:
            for _, port in process["listeners"]:
                owners.setdefault(port, set()).add(process["pid"])
        probes: dict[str, dict] = {}
        if processes:
            with httpx.Client(timeout=2.0, trust_env=False, follow_redirects=False) as client:
                for process in sorted(processes, key=lambda item: item["pid"]):
                    endpoints = []
                    for host, port in process["listeners"]:
                        url = f"http://{f'[{host}]' if ':' in host else host}:{port}"
                        if url not in probes:
                            health, health_meta, health_reason = _get(client, url + "/health")
                            _, models, reason = _get(client, url + "/v1/models", models=True)
                            entry = {
                                "url": url,
                                "health": health,
                                "models": models,
                                "reason": reason or health_reason,
                                "ambiguous_listener": len(owners[port]) > 1,
                                **(health_meta or {}),
                            }
                            probes[url] = entry
                        endpoints.append(dict(probes[url]))
                    details["services"].append(
                        {k: v for k, v in process.items() if k != "listeners"} | {"endpoints": endpoints}
                    )
        return (3 if limitations else 0), CommandResult(
            request.command,
            "partial" if limitations else "discovered",
            "incomplete" if limitations else "complete",
            limitations=tuple(sorted(limitations)),
            details=details,
        )
    except DiscoveryError as exc:
        return 4, CommandResult(request.command, "error", limitations=(str(exc),), details=details)
    except Exception:
        return 4, CommandResult(request.command, "error", limitations=("service_discovery_error",), details=details)
