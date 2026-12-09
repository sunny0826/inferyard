"""Local engines retain native/client_http completion, never inferred GPU drain."""

from __future__ import annotations

import asyncio
import json
import sys
from collections.abc import Callable
from copy import deepcopy
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    import httpx

    from inferyard.contracts.json_digest import JSONRecord, JSONValue

from inferyard.adapters.engine_fit import FitTransportError, parse_json_body
from inferyard.adapters.lab_adapter import LabAdapter
from inferyard.adapters.local_engines.protocol import (
    VERSION_PATHS, models, omlx_models_status, queue, sanitize_omlx_status,
    sanitize_polystrata_status, service,
)
from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES, prompt_cache_disabled
from inferyard.contracts.engine_timing import OMLX_DEFINITION, SERVER_DEFINITION, STRATA_DEFINITION
from inferyard.errors import PreflightError
from inferyard.platforms.identity import process_start_ticks
from inferyard.platforms.local_engines import verify_bound_service


class LocalEngineAdapter(LabAdapter):
    engine_id = "local_openai_v1"
    local_profile = True
    observation_mode = "native"

    def __init__(
        self,
        origin: str,
        *,
        secret: str | None = None,
        transport: httpx.AsyncBaseTransport | None = None,
        binding_verifier: Callable[[JSONRecord], JSONRecord] | None = None,
        start_ticks: Callable[[int], int] | None = None,
    ) -> None:
        super().__init__(origin, secret=secret, transport=transport)
        self._verify_binding = binding_verifier or verify_bound_service
        self._start_ticks = start_ticks or process_start_ticks
        self._service_binding, self._config = None, None
        self.queue_ready = self._verified = self._seeded_from_preflight = False

    @staticmethod
    def request_body(config, prompt, *, stream=True):
        body = {
            "model": config["engine"]["served_model"],
            "messages": [{"role": "user", "content": prompt}],
            "temperature": config["generation"]["temperature"],
            "max_tokens": config["generation"]["max_tokens"],
            "stream": stream,
            **({"stream_options": {"include_usage": True}} if stream else {}),
            **({"cache_prompt": False} if prompt_cache_disabled(config) else {}),
        }
        if config["engine"]["family"] in STRATA_SERVER_FAMILIES:
            m = config.get("model", {})
            ident = " ".join((config["engine"]["served_model"], m.get("display_name", ""), m.get("local_path", ""))).lower()
            if (mode := config["generation"].get("reasoning_mode")) is not None:
                body["reasoning_effort"] = ("high" if "qwen4-35b-a3b" in ident else "medium") if mode == "on" else "none"
        elif "reasoning_mode" in config["generation"]:
            body["chat_template_kwargs"] = {"enable_thinking": config["generation"]["reasoning_mode"] == "on"}
        return body

    async def _bound(self, deadline):
        self._verified = False
        async with asyncio.timeout_at(deadline):
            value = await asyncio.to_thread(self._verify_binding, self._config)
        if self._service_binding is not None and value != self._service_binding:
            raise PreflightError("local_engine_bound_service_changed")
        self._service_binding, self._verified = deepcopy(value), True
        return value

    def _same_incarnation(self):
        svc = self._service_binding
        if any(self._start_ticks(r["pid"]) != r["start_ticks"] for r in (svc, *svc.get("workers", ()))):
            raise PreflightError("local_engine_bound_service_changed")

    async def _confirm_bound(self, deadline):
        if self._verified:
            self._same_incarnation()
            return self._service_binding
        return await self._bound(deadline)

    def seed_verified_binding(self, config, service_binding):
        self._config, self._service_binding = deepcopy(config), deepcopy(service_binding)
        self._verified = self._seeded_from_preflight = True

    async def verify_service(self, seconds):
        await self._bound(asyncio.get_running_loop().time() + seconds)

    @staticmethod
    def _record_body(path, record, matrix):
        matrix[path] = record
        if record["available"] is not True:
            raise PreflightError("local_engine_observation_unavailable")
        return record["body"]

    async def _endpoint(self, path, deadline, matrix):
        return self._record_body(path, await self.inspect_endpoint(path, deadline=deadline), matrix)

    async def _polystrata_status(self, deadline, store):
        record = await self.inspect_endpoint("/status", deadline=deadline)
        if record["available"] is not True:
            store["/status"] = {**record, "body": None}
            raise PreflightError("local_engine_observation_unavailable")
        try:
            observed = sanitize_polystrata_status(record["body"])
        except FitTransportError:
            store["/status"] = {**record, "available": None, "missing_reason": "polystrata_status_invalid", "body": None}
            raise
        store["/status"] = {**record, "body": json.dumps(observed, sort_keys=True)}
        return observed

    def _record_omlx_status(self, record: JSONRecord, store: dict[str, JSONRecord]) -> JSONRecord:
        if record["available"] is not True:
            store["/api/status"] = {**record, "body": None}
            raise PreflightError("local_engine_observation_unavailable")
        try:
            observed = sanitize_omlx_status(record["body"])
        except FitTransportError:
            store["/api/status"] = {
                **record, "available": None, "missing_reason": "omlx_status_invalid", "body": None,
            }
            raise
        store["/api/status"] = {**record, "body": json.dumps(observed, sort_keys=True)}
        return observed

    async def _omlx_status(self, deadline: float, store: dict[str, JSONRecord]) -> JSONRecord:
        return self._record_omlx_status(await self.inspect_endpoint("/api/status", deadline=deadline), store)

    async def _discover_omlx(
        self, config: JSONRecord, deadline: float, matrix: dict[str, JSONRecord], expected_pid: int
    ) -> JSONRecord:
        served = str(config["engine"]["served_model"])
        paths = ("/v1/models", "/health", "/api/status", "/v1/models/status")
        r_models, r_health, r_status, r_models_status = await asyncio.gather(
            *(self.inspect_endpoint(p, deadline=deadline) for p in paths)
        )
        models(self._record_body("/v1/models", r_models, matrix), served, family="omlx")
        omlx_models_status(
            self._record_body("/v1/models/status", r_models_status, matrix),
            served,
            str(config["model"]["local_path"]),
        )
        health = parse_json_body(self._record_body("/health", r_health, matrix))
        status_obs = self._record_omlx_status(r_status, matrix)
        properties = service("omlx", status_obs, config, health=health, expected_pid=expected_pid)
        queue("omlx", served, None, status_obs)
        return properties

    async def _discover_strata(
        self, config: JSONRecord, deadline: float, matrix: dict[str, JSONRecord]
    ) -> JSONRecord:
        family, served = str(config["engine"]["family"]), str(config["engine"]["served_model"])
        ver_path = VERSION_PATHS[family]
        paths = ("/v1/models", "/health", ver_path, "/metrics/prometheus")
        r_models, r_health, r_ver, prom = await asyncio.gather(
            *(self.inspect_endpoint(p, deadline=deadline) for p in paths)
        )
        models(self._record_body("/v1/models", r_models, matrix), served, family=family)
        health = parse_json_body(self._record_body("/health", r_health, matrix))
        ver_payload = parse_json_body(self._record_body(ver_path, r_ver, matrix))
        properties = service(family, ver_payload, config, health=health)
        matrix["/metrics/prometheus"] = prom
        if prom["available"] is not True:
            queue(family, served, None, await self._polystrata_status(deadline, matrix))
        return properties

    async def _discover_standard(
        self, config: JSONRecord, deadline: float, matrix: dict[str, JSONRecord]
    ) -> JSONRecord:
        family, served = str(config["engine"]["family"]), str(config["engine"]["served_model"])
        ver_path = VERSION_PATHS[family]
        r_models, r_ver, r_metrics = await asyncio.gather(
            *(self.inspect_endpoint(p, deadline=deadline) for p in ("/v1/models", ver_path, "/metrics"))
        )
        models(self._record_body("/v1/models", r_models, matrix), served, family=family)
        ver_payload = parse_json_body(self._record_body(ver_path, r_ver, matrix))
        properties = service(family, ver_payload, config)
        self._record_body("/metrics", r_metrics, matrix)
        return properties

    async def discover(self, config: JSONRecord) -> JSONRecord:
        if self._config is not None and config != self._config:
            self._verified = self._seeded_from_preflight = False
        self._config = deepcopy(config)
        family = str(config["engine"]["family"])
        self.timing_definition = {
            "llama-cpp": SERVER_DEFINITION,
            "polystrata": STRATA_DEFINITION,
            "strata": STRATA_DEFINITION,
            "omlx": OMLX_DEFINITION,
        }.get(family)
        deadline = asyncio.get_running_loop().time() + config["execution"]["idle_wait_seconds"]
        matrix: dict[str, JSONRecord] = {}
        verify_step = self._confirm_bound if self._seeded_from_preflight else self._bound
        try:
            bound = await verify_step(deadline)
            if family == "omlx":
                properties = await self._discover_omlx(config, deadline, matrix, int(bound["pid"]))
            elif family in STRATA_SERVER_FAMILIES:
                properties = await self._discover_strata(config, deadline, matrix)
            else:
                properties = await self._discover_standard(config, deadline, matrix)
            await verify_step(deadline)
        except (FitTransportError, TimeoutError) as exc:
            raise PreflightError(f"local_engine_discovery_failed:{exc}") from exc
        self.capability_evidence = {
            "definition": "local-engine-observation.v1",
            "mode": "native",
            "engine": self.engine_id,
            "family": family,
            "generation": "/v1/chat/completions",
            "endpoints": matrix,
            "request_id_scope": "client_only",
            "native_cancel": {"value": None, "missing_reason": "request_cancel_endpoint_not_discovered"},
            "process_evidence": "bound_local_process_and_assets_not_engine_drain",
        }
        self._properties = properties
        return self.capability_evidence

    async def verify_properties(self, config):
        if config["engine"]["adapter"] != self.engine_id:
            raise PreflightError("local_engine_adapter_mismatch")
        if self._config is not None and config != self._config:
            raise PreflightError("local_engine_configuration_changed")
        self.drain_seconds = config["execution"]["idle_wait_seconds"]
        if self.capability_evidence is None:
            await self.discover(config)
        else:
            await self._bound(asyncio.get_running_loop().time() + config["execution"]["idle_wait_seconds"])
        return {"service": self._properties, "observation": self.capability_evidence}

    async def token_budget(self, config, prompt):
        return self.native_budget(config)

    async def verify_effective(self, config, expected_input_tokens, state):
        return self.native_parameters(config)

    async def generate(self, body, timeout, emit=lambda *args: None, *, before_send=None):
        if not self.queue_ready or self.native_uncertain:
            raise PreflightError("local_engine_queue_admission_required")
        self.queue_ready = False
        try:
            result = await super().generate(body, timeout, emit, before_send=before_send)
        except BaseException:
            self.native_uncertain = True
            raise
        if result is not None and result["execution_state"] != "completed":
            self.native_uncertain = True
        return result

    @staticmethod
    def _default_queue_source(family: str) -> str:
        if family == "omlx":
            return "/api/status"
        if family in STRATA_SERVER_FAMILIES:
            return "/metrics/prometheus"
        return "/metrics"

    @staticmethod
    def _log_queue_error(exc: Exception) -> None:
        cause = exc.__cause__
        suffix = f" from {type(cause).__name__}({cause})" if cause else ""
        print(f"local_engine_queue_unverified: {type(exc).__name__}({exc}){suffix}", file=sys.stderr)

    async def _read_queue_sample(
        self, family: str, deadline: float, signals: dict[str, JSONValue]
    ) -> tuple[str, str | None, JSONRecord | None]:
        if family == "omlx":
            return "/api/status", None, await self._omlx_status(deadline, signals)
        if family in STRATA_SERVER_FAMILIES:
            prom = await self.inspect_endpoint("/metrics/prometheus", deadline=deadline)
            signals["/metrics/prometheus"] = prom
            if prom["available"] is True:
                return "/metrics/prometheus", prom["body"], None
            return "/status", None, await self._polystrata_status(deadline, signals)
        return "/metrics", await self._endpoint("/metrics", deadline, signals), None

    async def _poll_queue_once(
        self, family: str, served: str, deadline: float
    ) -> dict[str, JSONValue]:
        signals: dict[str, JSONValue] = {}
        snapshot: JSONRecord = {
            "definition": "local-engine-queue.v1",
            "family": family,
            "served_model": served,
            "binding": deepcopy(self._service_binding),
            "source": self._default_queue_source(family),
            "raw_metrics": None,
            "observation": None,
            "client_uncertain": self.native_uncertain,
            "missing_reason": None,
        }
        try:
            source, raw_metrics, observed = await self._read_queue_sample(family, deadline, signals)
            snapshot["source"], snapshot["raw_metrics"] = source, raw_metrics
            snapshot["observation"] = queue(family, served, raw_metrics, observed)
            if snapshot["observation"]["idle"]:
                await self._confirm_bound(deadline)
        except asyncio.CancelledError:
            self.native_uncertain = True
            raise
        except (PreflightError, FitTransportError, TimeoutError) as exc:
            snapshot["observation"], snapshot["missing_reason"] = None, "local_engine_queue_unverified"
            self.native_uncertain = True
            self._log_queue_error(exc)
        snapshot["client_uncertain"] = self.native_uncertain
        signals["queue_snapshot"] = snapshot
        obs = snapshot["observation"]
        self.queue_ready = bool(obs and obs["idle"] and not self.native_uncertain)
        return signals

    async def wait_ready(
        self,
        seconds: float = 5,
        observe: Callable[[str, JSONRecord], None] | None = None,
    ) -> bool:
        self.queue_ready = False
        if self._config is None:
            raise PreflightError("local_engine_discovery_required")
        family, served = self._config["engine"]["family"], self._config["engine"]["served_model"]
        loop = asyncio.get_running_loop()
        deadline = loop.time() + seconds
        while True:
            signals = await self._poll_queue_once(family, served, deadline)
            if observe:
                observe(
                    "unknown",
                    {
                        "signals": signals,
                        "scope": "native_endpoints",
                        "missing_reason": "native_lifecycle_unavailable",
                        "cancellation": getattr(self, "native_cancellation", None),
                    },
                )
            if self.queue_ready:
                return True
            if self.native_uncertain or loop.time() >= deadline:
                return False
            await asyncio.sleep(min(0.02, max(0, deadline - loop.time())))
            if loop.time() >= deadline:
                return False
