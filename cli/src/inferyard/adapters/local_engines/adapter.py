"""Local engines retain native/client_http completion, never inferred GPU drain."""

import asyncio
import json
import sys
from copy import deepcopy

from inferyard.adapters.engine_fit import FitTransportError, parse_json_body
from inferyard.adapters.lab_adapter import LabAdapter
from inferyard.adapters.local_engines.protocol import (
    VERSION_PATHS, models, queue, sanitize_polystrata_status, service,
)
from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES, prompt_cache_disabled
from inferyard.contracts.engine_timing import SERVER_DEFINITION, STRATA_DEFINITION
from inferyard.errors import PreflightError
from inferyard.platforms.engine_fit_lmstudio import LMStudioObserver
from inferyard.platforms.identity import process_start_ticks
from inferyard.platforms.local_engines import verify_bound_service


class LocalEngineAdapter(LabAdapter):
    engine_id = "local_openai_v1"
    local_profile = True
    observation_mode = "native"

    def __init__(self, origin, *, secret=None, transport=None, binding_verifier=None, observer=None, start_ticks=None):
        super().__init__(origin, secret=secret, transport=transport)
        self._verify_binding = binding_verifier or verify_bound_service
        self._start_ticks = start_ticks or process_start_ticks
        self._observer, self._service_binding, self._config = observer, None, None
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

    async def discover(self, config):
        if self._config is not None and config != self._config:
            self._verified = self._seeded_from_preflight = False
        self._config = deepcopy(config)
        family = config["engine"]["family"]
        served = config["engine"]["served_model"]
        self.timing_definition = {"llama-cpp": SERVER_DEFINITION, "polystrata": STRATA_DEFINITION, "strata": STRATA_DEFINITION}.get(family)
        deadline = asyncio.get_running_loop().time() + config["execution"]["idle_wait_seconds"]
        matrix, verify_step = {}, (self._confirm_bound if self._seeded_from_preflight else self._bound)
        try:
            binding = await verify_step(deadline)
            if family == "lmstudio":
                self._observer = self._observer or LMStudioObserver(binding)
                models(await self._endpoint("/v1/models", deadline, matrix), served, family=family)
                async with asyncio.timeout_at(deadline):
                    payload = await self._observer.inspect()
                properties = service(family, payload, config)
                async with asyncio.timeout_at(deadline):
                    norm = queue(family, served, None, await self._observer.idle())
                matrix["lms:ps"] = {"available": True, "missing_reason": None, "status_code": None, "body": json.dumps(norm, sort_keys=True)}
            elif family in STRATA_SERVER_FAMILIES:
                ver_path = VERSION_PATHS[family]
                r_models, r_health, r_ver, prom = await asyncio.gather(
                    *(self.inspect_endpoint(p, deadline=deadline) for p in ("/v1/models", "/health", ver_path, "/metrics/prometheus"))
                )
                models(self._record_body("/v1/models", r_models, matrix), served, family=family)
                health = parse_json_body(self._record_body("/health", r_health, matrix))
                properties = service(family, parse_json_body(self._record_body(ver_path, r_ver, matrix)), config, health=health)
                matrix["/metrics/prometheus"] = prom
                if prom["available"] is not True:
                    queue(family, served, None, await self._polystrata_status(deadline, matrix))
            else:
                ver_path = VERSION_PATHS[family]
                r_models, r_ver, r_metrics = await asyncio.gather(
                    *(self.inspect_endpoint(p, deadline=deadline) for p in ("/v1/models", ver_path, "/metrics"))
                )
                models(self._record_body("/v1/models", r_models, matrix), served, family=family)
                properties = service(family, parse_json_body(self._record_body(ver_path, r_ver, matrix)), config)
                self._record_body("/metrics", r_metrics, matrix)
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

    async def wait_ready(self, seconds=5, observe=None):
        self.queue_ready = False
        if self._config is None:
            raise PreflightError("local_engine_discovery_required")
        family, served = self._config["engine"]["family"], self._config["engine"]["served_model"]
        loop = asyncio.get_running_loop()
        deadline = loop.time() + seconds
        default_src = "lms:ps" if family == "lmstudio" else "/metrics/prometheus" if family in STRATA_SERVER_FAMILIES else "/metrics"
        while True:
            signals = {}
            snapshot = {
                "definition": "local-engine-queue.v1",
                "family": family,
                "served_model": served,
                "binding": deepcopy(self._service_binding),
                "source": default_src,
                "raw_metrics": None,
                "observation": None,
                "client_uncertain": self.native_uncertain,
                "missing_reason": None,
            }
            try:
                if family == "lmstudio":
                    async with asyncio.timeout_at(deadline):
                        observed = await self._observer.idle()
                elif family in STRATA_SERVER_FAMILIES:
                    prom = await self.inspect_endpoint("/metrics/prometheus", deadline=deadline)
                    signals["/metrics/prometheus"] = prom
                    if prom["available"] is True:
                        snapshot["source"], snapshot["raw_metrics"], observed = "/metrics/prometheus", prom["body"], None
                    else:
                        snapshot["source"], observed = "/status", await self._polystrata_status(deadline, signals)
                else:
                    snapshot["raw_metrics"], observed = await self._endpoint("/metrics", deadline, signals), None
                snapshot["observation"] = queue(family, served, snapshot["raw_metrics"], observed)
                if snapshot["observation"]["idle"]:
                    await self._confirm_bound(deadline)
            except asyncio.CancelledError:
                self.native_uncertain = True
                raise
            except (PreflightError, FitTransportError, TimeoutError) as exc:
                snapshot["observation"], snapshot["missing_reason"], self.native_uncertain = None, "local_engine_queue_unverified", True
                cause = exc.__cause__
                print(
                    f"local_engine_queue_unverified: {type(exc).__name__}({exc})"
                    + (f" from {type(cause).__name__}({cause})" if cause else ""),
                    file=sys.stderr,
                )
            snapshot["client_uncertain"] = self.native_uncertain
            signals["queue_snapshot"] = snapshot
            self.queue_ready = bool(snapshot["observation"] and snapshot["observation"]["idle"] and not self.native_uncertain)
            if observe:
                observe("unknown", {"signals": signals, "scope": "native_endpoints", "missing_reason": "native_lifecycle_unavailable", "cancellation": getattr(self, "native_cancellation", None)})
            if self.queue_ready:
                return True
            if self.native_uncertain or loop.time() >= deadline:
                return False
            await asyncio.sleep(min(0.02, max(0, deadline - loop.time())))
