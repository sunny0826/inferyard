"""Pure validation for formal local service observations and queue samples."""

from __future__ import annotations

import hashlib
import re
from importlib.resources import files
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.adapters.engine_fit import (
    FitTransportError, _idle_metrics, common_service, parse_json_body,
)
from inferyard.contracts.engine_profiles import LOCAL_FAMILIES, STRATA_SERVER_FAMILIES
from inferyard.contracts.json_digest import is_nonneg_int
from inferyard.contracts.local_engines import parse_absolute_path

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

FAMILIES = LOCAL_FAMILIES
VERSION_PATHS = {
    "llama-cpp": "/props",
    "mlx-lm": "/version",
    "vllm": "/version",
    "omlx": "/api/status",
    "polystrata": "/v1/status",
    "strata": "/v1/status",
}
_STRATA_LOADED_METRIC = re.compile(r"^strata:model_loaded(?:\{[^}]*\})?\s+(\S+)(?:\s+\S+)?$")


def mlx_sources():
    return {
        k: hashlib.sha256(files("inferyard").joinpath(p).read_bytes()).hexdigest()
        for k, p in (
            ("local_engine_source_sha256", "data/local_engine/mlx_server.py"),
            ("generation_queue_source_sha256", "data/engine_fit/mlx_server.py"),
        )
    }


def models(raw, served_model, *, family=None):
    listing = parse_json_body(raw).get("data")
    if not isinstance(listing, list) or not listing or any(not isinstance(i, dict) for i in listing):
        raise FitTransportError("served_model_unverified")
    if family in STRATA_SERVER_FAMILIES:
        primary = [i for i in listing if "alias_of" not in i]
        aliases = [i for i in listing if "alias_of" in i]
        if (
            len(primary) != 1 or primary[0].get("id") != served_model
            or any(not isinstance(i.get("id"), str) or not i["id"].strip() or i.get("alias_of") != served_model for i in aliases)
        ):
            raise FitTransportError("served_model_unverified")
    elif len(listing) != 1 or listing[0].get("id") != served_model:
        raise FitTransportError("served_model_unverified")


def _polystrata_context(payload):
    ctx = payload.get("context") if isinstance(payload.get("context"), dict) else {}
    return next((c for c in (payload.get("max_context"), payload.get("cache_max_tokens"), ctx.get("max_positions"), ctx.get("native")) if type(c) is int and c > 0), None)


def _strata_server_service(family, payload, config, health):
    served, expected_ctx = config["engine"]["served_model"], config["conditions"]["context_size"]
    reported_ctx = _polystrata_context(payload)
    version = payload.get("engine")
    for bad, reason in (
        (not isinstance(health, dict) or health.get("service") != "strata", "polystrata_service_unverified"),
        (health.get("loaded") is not True, "polystrata_model_not_loaded"),
        ("model" in health and health.get("model") != served, "served_model_unverified"),
        ("max_context" in health and health["max_context"] is not None and (type(health["max_context"]) is not int or health["max_context"] != expected_ctx), "polystrata_context_mismatch"),
        (payload.get("service") != "strata", "polystrata_service_unverified"),
        ("loaded" in payload and payload.get("loaded") is not True, "polystrata_model_not_loaded"),
        (payload.get("model") != served, "served_model_unverified"),
        (reported_ctx is None or reported_ctx != expected_ctx, "polystrata_context_mismatch"),
        (not isinstance(version, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.+_/\- ]{0,127}", version.strip()), "engine_version_unverified"),
    ):
        if bad:
            raise FitTransportError(reason)
    return {"engine": family, "version": version.strip(), "served_model": served, "max_context": reported_ctx, "version_source": VERSION_PATHS[family]}


def sanitize_polystrata_status(raw_body: str) -> dict:
    """Validate and keep only typed queue-admission fields from PolyStrata /status."""
    payload = parse_json_body(raw_body)
    busy, queued = payload.get("busy"), payload.get("queued")
    if type(busy) is not bool or "queued" not in payload or not is_nonneg_int(queued):
        raise FitTransportError("polystrata_status_invalid")
    sanitized: dict[str, bool | int] = {"busy": busy, "queued": queued}
    if "loaded" in payload:
        if type(payload["loaded"]) is not bool:
            raise FitTransportError("polystrata_status_invalid")
        sanitized["loaded"] = payload["loaded"]
    return sanitized


def sanitize_omlx_status(raw_body: str) -> JSONRecord:
    """Validate and keep only typed status and queue fields from oMLX /api/status."""
    payload = parse_json_body(raw_body)
    status = payload.get("status")
    active = payload.get("active_requests")
    waiting = payload.get("waiting_requests")
    loading = payload.get("models_loading")
    if (
        status != "ok"
        or not is_nonneg_int(active)
        or not is_nonneg_int(waiting)
        or not is_nonneg_int(loading)
    ):
        raise FitTransportError("omlx_status_invalid")
    sanitized: JSONRecord = {
        "status": status,
        "active_requests": active,
        "waiting_requests": waiting,
        "models_loading": loading,
    }
    if "version" in payload:
        ver = payload.get("version")
        if not isinstance(ver, str) or not ver.strip():
            raise FitTransportError("omlx_status_invalid")
        sanitized["version"] = ver.strip()
    return sanitized


def _parse_omlx_status_entry(raw: str, served_model: str) -> str:
    entries = parse_json_body(raw).get("models")
    if not isinstance(entries, list) or len(entries) != 1 or not isinstance(entries[0], dict):
        raise FitTransportError("served_model_unverified")
    entry = entries[0]
    model_path = entry.get("model_path")
    if entry.get("id") != served_model or not isinstance(model_path, str) or not model_path.strip():
        raise FitTransportError("served_model_unverified")
    return model_path


def _same_resolved_local_path(model_path: str, expected_model_path: str) -> bool:
    actual, expected = Path(model_path), Path(expected_model_path)
    if not actual.is_absolute() or not expected.is_absolute():
        return False
    try:
        return actual.resolve() == expected.resolve()
    except OSError:
        return False


def omlx_models_status(
    raw: str,
    served_model: str,
    expected_model_path: str,
    *,
    resolve_local: bool = True,
) -> None:
    """Validate oMLX /v1/models/status exposes the single expected model id and path."""
    model_path = _parse_omlx_status_entry(raw, served_model)
    actual_pure = parse_absolute_path(model_path)
    expected_pure = parse_absolute_path(expected_model_path)
    if actual_pure is None or expected_pure is None or type(actual_pure) is not type(expected_pure):
        raise FitTransportError("served_model_unverified")
    if actual_pure == expected_pure:
        return
    if not resolve_local or not _same_resolved_local_path(model_path, expected_model_path):
        raise FitTransportError("served_model_unverified")


def _omlx_service(
    payload: JSONRecord,
    config: JSONRecord,
    health: JSONRecord | None,
    *,
    expected_pid: int | None = None,
) -> JSONRecord:
    served = config["engine"]["served_model"]
    if not isinstance(health, dict) or health.get("status") != "healthy":
        raise FitTransportError("omlx_service_unverified")
    if expected_pid is not None:
        observed_pid = health.get("pid")
        if type(observed_pid) is not int or observed_pid != expected_pid:
            raise FitTransportError("omlx_service_unverified")
    if payload.get("status") != "ok":
        raise FitTransportError("omlx_service_unverified")
    version = payload.get("version")
    if not isinstance(version, str) or not re.fullmatch(r"v?[0-9][A-Za-z0-9.+_-]{0,127}", version.strip()):
        raise FitTransportError("engine_version_unverified")
    return {
        "engine": "omlx",
        "version": version.strip(),
        "served_model": served,
        "version_source": VERSION_PATHS["omlx"],
    }


def service(
    family: str,
    payload: JSONRecord,
    config: JSONRecord,
    *,
    sources: JSONRecord | None = None,
    health: JSONRecord | None = None,
    expected_pid: int | None = None,
) -> JSONRecord:
    served = config["engine"]["served_model"]
    if family in STRATA_SERVER_FAMILIES:
        return _strata_server_service(family, payload, config, health)
    if family == "omlx":
        return _omlx_service(payload, config, health, expected_pid=expected_pid)
    if family == "llama-cpp":
        return common_service(family, payload, served, FitTransportError)
    if family == "mlx-lm":
        _ = sources
        if (
            payload.get("local_engine_protocol") != "mlx-lm-formal.v1"
            or payload.get("synthetic") is not False
            or type(payload.get("max_model_len")) is not int
            or payload["max_model_len"] != config["conditions"]["context_size"]
        ):
            raise FitTransportError("mlx_service_protocol_unverified")
    version = payload.get("version")
    if not isinstance(version, str) or not re.fullmatch(r"[0-9][A-Za-z0-9.+_-]{0,127}", version):
        raise FitTransportError("engine_version_unverified")
    return {"engine": family, "version": version, "served_model": served, "version_source": VERSION_PATHS[family]}


def _polystrata_prometheus_loaded(raw_metrics: str) -> None:
    for line in raw_metrics.splitlines():
        s = line.strip()
        if s and not s.startswith("#") and (m := _STRATA_LOADED_METRIC.fullmatch(s)):
            try:
                val = float(m.group(1))
            except ValueError as exc:
                raise FitTransportError("invalid_metrics_value") from exc
            if val != 1.0:
                raise FitTransportError("polystrata_model_not_loaded")


def _omlx_queue(raw_metrics: str | None, observation: JSONValue) -> JSONRecord:
    if raw_metrics is not None or not isinstance(observation, dict):
        raise FitTransportError("omlx_status_invalid")
    status = observation.get("status")
    active = observation.get("active_requests")
    waiting = observation.get("waiting_requests")
    loading = observation.get("models_loading")
    if (
        status != "ok"
        or not is_nonneg_int(active)
        or not is_nonneg_int(waiting)
        or not is_nonneg_int(loading)
    ):
        raise FitTransportError("omlx_status_invalid")
    return {
        "idle": active == 0 and waiting == 0 and loading == 0,
        "active_requests": active,
        "waiting_requests": waiting,
        "models_loading": loading,
    }


def _strata_queue(raw_metrics: str | None, observation: JSONValue) -> JSONRecord:
    if raw_metrics is not None:
        if not isinstance(raw_metrics, str):
            raise FitTransportError("missing_idle_metrics")
        _polystrata_prometheus_loaded(raw_metrics)
        return _idle_metrics("llama-cpp", raw_metrics)
    if not isinstance(observation, dict) or type(observation.get("busy")) is not bool:
        raise FitTransportError("polystrata_status_invalid")
    if "loaded" in observation and observation["loaded"] is not True:
        raise FitTransportError("polystrata_model_not_loaded")
    if "queued" not in observation or not is_nonneg_int(observation["queued"]):
        raise FitTransportError("polystrata_status_invalid")
    busy, queued = observation["busy"], observation["queued"]
    return {"idle": (not busy) and queued == 0, "busy": busy, "queued": queued}


def queue(
    family: str,
    served_model: str,
    raw_metrics: str | None,
    observation: JSONValue = None,
) -> JSONRecord:
    _ = served_model
    if family == "omlx":
        return _omlx_queue(raw_metrics, observation)
    if family in STRATA_SERVER_FAMILIES:
        return _strata_queue(raw_metrics, observation)
    if not isinstance(raw_metrics, str):
        raise FitTransportError("missing_idle_metrics")
    return _idle_metrics(family, raw_metrics)
