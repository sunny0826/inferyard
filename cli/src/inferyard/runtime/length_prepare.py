"""Operator-bound length preparation and bounded measured search; management calls only."""

import asyncio
import hashlib
from dataclasses import asdict

from inferyard.contracts.length_spec import validate_spec
from inferyard.contracts.validation import json_bytes
from inferyard.errors import EvidenceError, PreflightError
from inferyard.evidence.storage import atomic_bytes, new_output, read_json, sha256_file
from inferyard.provenance import tool_source_hash
from inferyard.registry import adapter_factory
from inferyard.runtime.batch_state import bind_service
from inferyard.runtime.runner import Dependencies, resolve_secret, transport_config
from inferyard.runtime.template_tokens import count_template


async def fit_length(spec, counter, *, observe=lambda record: None):
    validate_spec(spec)
    limit = min(
        spec["max_repetitions"],
        (spec["max_characters"] - len(spec["prefix"]) - len(spec["suffix"]))
        // len(spec["padding_unit"]),
    )
    tried, trace = set(), []
    low, high, candidate = 0, None, 0
    while len(trace) < spec["max_probes"]:
        if candidate in tried or not 0 <= candidate <= limit:
            break
        tried.add(candidate)
        prompt = spec["prefix"] + spec["padding_unit"] * candidate + spec["suffix"]
        measurement = await counter(prompt)
        count = measurement.get("input_tokens")
        if type(count) is not int or count < 0 or measurement.get("verification") != "verified":
            raise EvidenceError("length_counter_unverified")
        record = {
            "repetitions": candidate,
            "prompt_sha256": hashlib.sha256(prompt.encode()).hexdigest(),
            "measurement": measurement,
        }
        trace.append(record)
        observe(record)
        if abs(count - spec["target_tokens"]) <= spec["tolerance_tokens"]:
            return {"status": "matched", "prompt": prompt, "selected": record, "probes": trace}
        if count < spec["target_tokens"]:
            low = candidate
            candidate = (low + high) // 2 if high is not None else min(limit, max(1, candidate * 2))
        else:
            high = candidate
            candidate = (low + high) // 2
    return {
        "status": "search_exhausted",
        "prompt": None,
        "selected": None,
        "probes": trace,
        "reason": "bounded_search_did_not_find_match_not_proof_of_impossibility",
    }


async def prepare(request, dependencies=None):
    spec = read_json(request.length_spec)
    validate_spec(spec)
    loaded, binding = bind_service(request.config, request.endpoint_url, request.server_pid)
    config = loaded.config.to_dict()
    if (
        spec["target_tokens"] + spec["tolerance_tokens"] + config["generation"]["max_tokens"]
        > config["conditions"]["context_size"]
    ):
        raise PreflightError("declared_length_context_budget_exceeded")
    deps = dependencies or Dependencies(adapter=adapter_factory(config["engine"]["adapter"]))
    secret = resolve_secret(config)
    with deps.lock() as lock:
        if lock.state and lock.state.get("dirty"):
            raise PreflightError("length_preparation_requires_clean_service")
        identity, files = deps.preflight(config)
        adapter = deps.adapter(identity["origin"], secret=secret)
        try:
            guard_config = transport_config(config, adapter)
            deps.guard(guard_config, files)
            if adapter.redactor.clean(spec) != spec:
                raise EvidenceError("length_spec_contains_redacted_input")
            props = await adapter.verify_properties(config)
            if getattr(adapter, "template_identity", None) is not None:
                identity["template_identity"] = adapter.template_identity
            if not await adapter.wait_idle(config["execution"]["idle_wait_seconds"]):
                raise PreflightError("length_preparation_service_not_idle")
            new_output(request.out, [request.length_spec, request.config.source])
            for name, value in (
                ("spec.json", spec),
                ("config.frozen.json", config),
                ("service-binding.json", binding),
                ("service.props.json", props),
                ("identity.json", {**identity, "files": [asdict(f) for f in files]}),
            ):
                atomic_bytes(request.out / name, json_bytes(value))
            trace = []

            async def count(prompt):
                deps.guard(guard_config, files)
                measurement = await count_template(adapter, config, prompt)
                deps.guard(guard_config, files)
                return measurement

            def observe(record):
                trace.append(record)
                atomic_bytes(request.out / "probes.json", json_bytes(trace), overwrite=True)

            try:
                async with asyncio.timeout(spec["max_wall_seconds"]):
                    result = await fit_length(spec, count, observe=observe)
            except TimeoutError:
                result = {
                    "status": "wall_budget_exhausted",
                    "prompt": None,
                    "selected": None,
                    "probes": trace,
                }
            prompt = result.pop("prompt")
            if prompt is not None:
                atomic_bytes(request.out / "prompt.txt", prompt.encode())
            result.update(
                tool_source_sha256=tool_source_hash(),
                scope="model_specific_performance_text_not_shared_quality_corpus",
                limitations=[
                    "preparation_not_benchmark",
                    "requires_frozen_plan_and_runtime_recheck",
                ],
            )
            atomic_bytes(request.out / "result.json", json_bytes(result))
            manifest = {
                "files": {p.name: sha256_file(p) for p in request.out.iterdir() if p.is_file()}
            }
            atomic_bytes(request.out / "preparation-manifest.json", json_bytes(manifest))
            return result, prompt is not None
        finally:
            await adapter.close()
