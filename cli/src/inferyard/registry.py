"""Inspectable, packaged catalogues; listing a method never claims implementation."""

from importlib.resources import files

from inferyard import SCHEMA_VERSION
from inferyard.contracts.validation import strict_json_loads, validate_document
from inferyard.errors import ContractError

WINDOWS_BATCH_ADAPTERS = ("kvmem", "ninfer", "prism_llama_server_v1")

_STATIC_COMPONENTS = (
    ("prism_llama_server_v1", "adapter", "Linux/Windows/macOS CPU, Windows CUDA and macOS Metal; Prism b10743-adfffbe41, one slot"),
    ("llama_cpp_b11146_v1", "adapter", "Linux CPU, upstream b11146-7fe450e19, one slot; cache disabled"),
    ("linux-resource.v2", "collector", "Linux memory, bound-process CPU, host swap, thermal zones and CPUFreq policies"),
    ("windows-resource.v1", "collector", "Windows Prism batch available memory and bound-process RSS; CPU, swap, temperature, frequency, GPU and energy not collected"),
    ("macos-resource.v1", "collector", "macOS available memory, bound-process RSS/CPU and host swap; read-only AppleSMC temperature; frequency and GPU/energy unavailable"),
    ("closed_concurrency.v1", "extension_protocol", "closed load 1/2/4; separate contract from serial trials"),
    ("native_tools.v1", "extension_protocol", "deterministic mock functions; ordinary and tool SSE"),
    ("total_observer_control.v1", "extension_protocol", "full observer ABBA with independent common guardian"),
    ("same_base_quantization.v1", "extension_protocol", "receipt and actual artifact verification; performance gate separate"),
    ("conditional_events.v1", "extension_protocol", "true token/queue/startup event imports; no inferred events"),
    ("linux-memory.v1", "collector", "MemAvailable and process RSS; expanded CPU metrics pending"),
    ("windows-memory.v1", "collector", "Windows available physical memory and bound-process working set; single execution"),
    ("macos-memory.v1", "collector", "macOS available memory estimate and bound-process RSS; single execution"),
)


def catalogue(kind):
    if kind == "components":
        return components()
    if (filename := {"methods": "methods.json", "metrics": "metrics.json"}.get(kind)) is None:
        raise ContractError("catalogue.kind", "unsupported catalogue")
    document = strict_json_loads(files("inferyard").joinpath("data", filename).read_text(encoding="utf-8"))
    if kind == "metrics":
        for item in document["items"]:
            validate_document("metric_definition", item)
    elif len(ids := [item["method_id"] for item in document["items"]]) != len(set(ids)):
        raise ContractError("catalogue.items", "duplicate method identifier")
    return document


def components():
    from inferyard.analysis.scoring import CATEGORIES, scorer_hash
    from inferyard.contracts.json_digest import SCORER_VERSION

    identity = scorer_hash()
    return {
        "schema_version": SCHEMA_VERSION,
        "items": [
            *[
                {
                    "component_id": engine, "kind": "adapter", "status": "implemented",
                    "scope": f"Windows serial text; {kind}; lab_observation.v1 patch required",
                    "collector": "windows-memory.v1", "live_verification_required": True,
                }
                for engine, kind in (("kvmem", "GGUF"), ("ninfer", "native container"))
            ],
            *[
                {"component_id": cid, "kind": kind, "status": "implemented", "scope": scope, "live_verification_required": True}
                for cid, kind, scope in _STATIC_COMPONENTS
            ],
            *[
                {
                    "component_id": f"{category}.{SCORER_VERSION}", "kind": "scorer",
                    "status": "implemented", "category": category, "sha256": identity,
                    "live_verification_required": False,
                }
                for category in CATEGORIES
            ],
        ],
    }


def adapter_factory(identifier):
    if identifier == "local_openai_v1":
        from inferyard.adapters.local_engines import LocalEngineAdapter

        return LocalEngineAdapter
    from inferyard.adapters.lab_adapter import KVMemAdapter, NInferAdapter
    from inferyard.adapters.prism import LlamaCppAdapter, PrismAdapter

    factory = {
        "kvmem": KVMemAdapter, "ninfer": NInferAdapter, "prism_llama_server_v1": PrismAdapter,
        "llama_cpp_b11146_v1": LlamaCppAdapter,
    }.get(identifier)
    if factory is None:
        raise ContractError("config.engine.adapter", "adapter is not implemented")
    return factory


def collector_factory(identifier):
    from inferyard.platforms.environment_observer import RESOURCE_SAMPLERS
    from inferyard.platforms.telemetry import Sampler

    if sampler := RESOURCE_SAMPLERS.get(identifier):
        return sampler
    if identifier not in ("linux-memory.v1", "windows-memory.v1", "macos-memory.v1"):
        raise ContractError("collector", "collector is not implemented")
    return Sampler


def registered_score(case, answer, policy):
    from inferyard.analysis.scoring import CATEGORIES, score_case

    if case["category"] not in CATEGORIES:
        raise ContractError("case.category", "scorer is not registered")
    return score_case(case, answer, policy)


def require_execution_support(plan, loaded):
    from inferyard.contracts.json_digest import SCORER_VERSION

    if plan["experiment"]["definition_versions"] != {"measurement": "phase2.v1", "scoring": SCORER_VERSION, "comparison": "phase2.v1"}:
        raise ContractError("experiment.definition_versions", "unsupported execution definitions")
    for workload in plan["experiment"]["workloads"]:
        adapter_factory(loaded[workload["workload_id"]].config.to_dict()["engine"]["adapter"])


def adapter_collector_id(identifier, *, batch=False):
    from inferyard.platforms.resources import resource_collector_id

    if identifier in ("kvmem", "ninfer"):
        return "windows-memory.v1"
    collector = resource_collector_id()
    return "windows-memory.v1" if collector == "windows-resource.v1" and not batch else collector
