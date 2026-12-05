"""Local engines retain native/client_http completion, never inferred GPU drain."""

import asyncio
import json
import sys
import time
from copy import deepcopy

from inferyard.adapters.engine_fit import FitTransportError, parse_json_body
from inferyard.adapters.lab_adapter import LabAdapter
from inferyard.adapters.local_engines.protocol import (
    VERSION_PATHS,
    models,
    queue,
    sanitize_polystrata_status,
    service,
)
from inferyard.contracts.engine_profiles import STRATA_SERVER_FAMILIES
from inferyard.contracts.engine_timing import SERVER_DEFINITION, STRATA_DEFINITION
from inferyard.contracts.engine_tuning import prompt_cache_disabled
from inferyard.errors import PreflightError
from inferyard.platforms.engine_fit_lmstudio import LMStudioObserver
from inferyard.platforms.identity import process_start_ticks
from inferyard.platforms.local_engines import verify_bound_service


class LocalEngineAdapter(LabAdapter):
    engine_id = "local_openai_v1"
    local_profile = True
    observation_mode = "native"

    def __init__(
        self,
        origin,
        *,
        secret=None,
        transport=None,
        binding_verifier=None,
        observer=None,
        start_ticks=None,
    ):
        super().__init__(origin, secret=secret, transport=transport)
        self._verify_binding = binding_verifier or verify_bound_service
        self._start_ticks = start_ticks or process_start_ticks
        self._observer = observer
        self._service_binding = None
        self._config = None
        self.queue_ready = False
        # Full binding verified for this service; requests only re-check incarnations.
        self._verified = False
        self._seeded_from_preflight = False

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
            model = config.get("model", {})
            identity = " ".join(
                (
                    config["engine"]["served_model"],
                    model.get("display_name", ""),
                    model.get("local_path", ""),
                )
            ).lower()
            native_qwen4 = "qwen4-35b-a3b" in identity
            reasoning_mode = config["generation"].get("reasoning_mode")
            if reasoning_mode is not None:
                effort = "high" if native_qwen4 else "medium"
                body["reasoning_effort"] = effort if reasoning_mode == "on" else "none"
        elif "reasoning_mode" in config["generation"]:
            body["chat_template_kwargs"] = {
                "enable_thinking": config["generation"]["reasoning_mode"] == "on"
            }
        return body

    async def _bound(self, deadline):
        self._verified = False
        async with asyncio.timeout_at(deadline):
            value = await asyncio.to_thread(self._verify_binding, self._config)
        if self._service_binding is not None and value != self._service_binding:
            raise PreflightError("local_engine_bound_service_changed")
        self._service_binding = deepcopy(value)
        self._verified = True
        return value

    def _same_incarnation(self):
        """Start ticks are unique per process lifetime, so this proves no root or worker
        was replaced since the last full verification without repeating it."""
        service = self._service_binding
        for row in (service, *service.get("workers", ())):
            if self._start_ticks(row["pid"]) != row["start_ticks"]:
                raise PreflightError("local_engine_bound_service_changed")

    async def _confirm_bound(self, deadline):
        """Fully verify once per run; per-request checks only prove the same incarnations."""
        if self._verified:
            self._same_incarnation()
            return self._service_binding
        return await self._bound(deadline)

    def seed_verified_binding(self, config, service_binding):
        """Adopt the full binding already verified during static_preflight."""
        self._config = deepcopy(config)
        self._service_binding = deepcopy(service_binding)
        self._verified = True
        self._seeded_from_preflight = True

    async def verify_service(self, seconds):
        """Full end-of-run verification: catches changes start ticks cannot (tree, mappings)."""
        await self._bound(time.monotonic() + seconds)

    async def _endpoint(self, path, deadline, matrix):
        record = await self.inspect_endpoint(path, deadline=deadline)
        matrix[path] = record
        if record["available"] is not True:
            raise PreflightError("local_engine_observation_unavailable")
        return record["body"]

    async def _polystrata_status(self, deadline, store):
        record = await self.inspect_endpoint("/status", deadline=deadline)
        if record["available"] is not True:
            store["/status"] = {**record, "body": None}
            raise PreflightError("local_engine_observation_unavailable")
        try:
            observed = sanitize_polystrata_status(record["body"])
        except FitTransportError:
            store["/status"] = {
                **record,
                "available": None,
                "missing_reason": "polystrata_status_invalid",
                "body": None,
            }
            raise
        store["/status"] = {**record, "body": json.dumps(observed, sort_keys=True)}
        return observed

    @staticmethod
    def _record_body(path, record, matrix):
        matrix[path] = record
        if record["available"] is not True:
            raise PreflightError("local_engine_observation_unavailable")
        return record["body"]

    async def discover(self, config):
        if self._config is not None and config != self._config:
            self._verified = False
            self._seeded_from_preflight = False
        self._config = deepcopy(config)
        family = config["engine"]["family"]
        self.timing_definition = {
            "llama-cpp": SERVER_DEFINITION,
            "polystrata": STRATA_DEFINITION,
            "strata": STRATA_DEFINITION,
        }.get(family)
        deadline = time.monotonic() + config["execution"]["idle_wait_seconds"]
        matrix = {}
        verify_step = self._confirm_bound if self._seeded_from_preflight else self._bound
        try:
            binding = await verify_step(deadline)
            if family == "lmstudio" and self._observer is None:
                self._observer = LMStudioObserver(binding)
            if family == "lmstudio":
                models(
                    await self._endpoint("/v1/models", deadline, matrix),
                    config["engine"]["served_model"],
                    family=family,
                )
                async with asyncio.timeout_at(deadline):
                    payload = await self._observer.inspect()
                properties = service(family, payload, config)
                async with asyncio.timeout_at(deadline):
                    normalized = queue(
                        family, config["engine"]["served_model"], None, await self._observer.idle()
                    )
                matrix["lms:ps"] = {
                    "available": True,
                    "missing_reason": None,
                    "status_code": None,
                    "body": json.dumps(normalized, sort_keys=True),
                }
            elif family in STRATA_SERVER_FAMILIES:
                ver_path = VERSION_PATHS[family]
                r_models, r_health, r_ver, prom = await asyncio.gather(
                    self.inspect_endpoint("/v1/models", deadline=deadline),
                    self.inspect_endpoint("/health", deadline=deadline),
                    self.inspect_endpoint(ver_path, deadline=deadline),
                    self.inspect_endpoint("/metrics/prometheus", deadline=deadline),
                )
                models(
                    self._record_body("/v1/models", r_models, matrix),
                    config["engine"]["served_model"],
                    family=family,
                )
                health = parse_json_body(self._record_body("/health", r_health, matrix))
                payload = parse_json_body(self._record_body(ver_path, r_ver, matrix))
                properties = service(family, payload, config, health=health)
                matrix["/metrics/prometheus"] = prom
                if prom["available"] is not True:
                    sanitized = await self._polystrata_status(deadline, matrix)
                    queue(family, config["engine"]["served_model"], None, sanitized)
            else:
                ver_path = VERSION_PATHS[family]
                r_models, r_ver, r_metrics = await asyncio.gather(
                    self.inspect_endpoint("/v1/models", deadline=deadline),
                    self.inspect_endpoint(ver_path, deadline=deadline),
                    self.inspect_endpoint("/metrics", deadline=deadline),
                )
                models(
                    self._record_body("/v1/models", r_models, matrix),
                    config["engine"]["served_model"],
                    family=family,
                )
                payload = parse_json_body(self._record_body(ver_path, r_ver, matrix))
                properties = service(family, payload, config)
                self._record_body("/metrics", r_metrics, matrix)
            await verify_step(deadline)
        except (FitTransportError, TimeoutError) as exc:
            raise PreflightError("local_engine_discovery_failed:" + str(exc)) from exc
        self.capability_evidence = {
            "definition": "local-engine-observation.v1",
            "mode": "native",
            "engine": self.engine_id,
            "family": family,
            "generation": "/v1/chat/completions",
            "endpoints": matrix,
            "request_id_scope": "client_only",
            "native_cancel": {
                "value": None,
                "missing_reason": "request_cancel_endpoint_not_discovered",
            },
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
            await self._bound(time.monotonic() + config["execution"]["idle_wait_seconds"])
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
        family = self._config["engine"]["family"]
        deadline = time.monotonic() + seconds
        while True:
            signals = {}
            snapshot = {
                "definition": "local-engine-queue.v1",
                "family": family,
                "served_model": self._config["engine"]["served_model"],
                "binding": deepcopy(self._service_binding),
                "source": (
                    "lms:ps"
                    if family == "lmstudio"
                    else "/metrics/prometheus"
                    if family in STRATA_SERVER_FAMILIES
                    else "/metrics"
                ),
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
                        snapshot["source"] = "/metrics/prometheus"
                        snapshot["raw_metrics"] = prom["body"]
                        observed = None
                    else:
                        snapshot["source"] = "/status"
                        observed = await self._polystrata_status(deadline, signals)
                else:
                    snapshot["raw_metrics"] = await self._endpoint("/metrics", deadline, signals)
                    observed = None
                snapshot["observation"] = queue(
                    family, snapshot["served_model"], snapshot["raw_metrics"], observed
                )
                # Verify after the idle read: the same incarnation held the listener for it.
                if snapshot["observation"]["idle"]:
                    await self._confirm_bound(deadline)
            except asyncio.CancelledError:
                self.native_uncertain = True
                raise
            except (PreflightError, FitTransportError, TimeoutError) as exc:
                snapshot["observation"] = None
                snapshot["missing_reason"] = "local_engine_queue_unverified"
                self.native_uncertain = True
                cause = exc.__cause__
                print(
                    "local_engine_queue_unverified: "
                    + f"{type(exc).__name__}({exc})"
                    + (f" from {type(cause).__name__}({cause})" if cause else ""),
                    file=sys.stderr,
                )
            snapshot["client_uncertain"] = self.native_uncertain
            signals["queue_snapshot"] = snapshot
            self.queue_ready = (
                snapshot["observation"] is not None
                and snapshot["observation"]["idle"]
                and not self.native_uncertain
            )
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
            if self.native_uncertain or time.monotonic() >= deadline:
                return False
            await asyncio.sleep(min(0.02, max(0, deadline - time.monotonic())))
