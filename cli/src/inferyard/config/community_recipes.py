"""Pure platform config recipe builders for community candidates."""

from __future__ import annotations

from copy import deepcopy
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.config.local_engines.candidate_batch import validate_port
from inferyard.contracts.context_speed_profile import CASES as _CS_CASES, GENERATION as _CS_GENERATION
from inferyard.contracts.schemas import CONFIG_DEFAULTS
from inferyard.platforms.startup_arguments import replace_arguments
from inferyard.provisioning.preparation_io import PreparationError, sha256

if TYPE_CHECKING:
    from collections.abc import Sequence

    from inferyard.contracts.json_digest import JSONRecord
    from inferyard.platforms.identity import FileIdentity

_GGUF_PACKING = {15: "Q4_K_M", 7: "Q8_0", 0: "F32", 1: "F16"}


@dataclass(frozen=True)
class PlatformCandidateInputs:
    selected: JSONRecord
    model: FileIdentity
    metadata: JSONRecord
    template: str
    template_path: Path
    engine: FileIdentity
    bundle_path: Path
    bundle_version: str
    results: Path
    repo: str = "local"
    revision: str | None = None
    port: int = 48857
    max_tokens: int = 512
    reasoning_mode: str = "off"


@dataclass(frozen=True)
class CommunityConfigSpec:
    inputs: PlatformCandidateInputs
    device_id: str
    release: str
    manifest_path: Path | str
    display_name: str
    packing: str
    generation_overrides: JSONRecord
    background_load: str
    ngl: str
    middle_args: Sequence[str]
    trailing_args: Sequence[str] = ()
    execution_overrides: JSONRecord | None = None
    evidence_override: JSONRecord | None = None
    service_rss_required: bool = False
    environment: JSONRecord | None = None


def build_macos_config(
    inputs: PlatformCandidateInputs,
    *,
    manifest_path: Path | str,
    release: str,
    environment: JSONRecord,
) -> JSONRecord:
    thinking = '{"enable_thinking":true}' if inputs.reasoning_mode == "on" else '{"enable_thinking":false}'
    return build_community_config(
        CommunityConfigSpec(
            inputs=inputs,
            device_id="LAB-MACOS-001",
            release=release,
            manifest_path=manifest_path,
            display_name=str(inputs.metadata.get("general.name") or Path(inputs.model.path).stem),
            packing=next((n for n in ("PTQ1_0", "PQ2_0") if n in Path(inputs.model.path).name), "GGUF"),
            generation_overrides={"temperature": 0.7, "top_p": 0.8, "top_k": 20, "presence_penalty": 1.5},
            background_load="macOS desktop; recheck actual load before freezing a trial",
            ngl="99" if inputs.selected["mode"] == "metal" else "0",
            middle_args=("--chat-template-kwargs", thinking),
            service_rss_required=True,
            environment=environment,
        )
    )


def build_windows_config(
    inputs: PlatformCandidateInputs,
    *,
    receipt: JSONRecord,
) -> JSONRecord:
    mode = inputs.selected["mode"]
    packing = _GGUF_PACKING.get(inputs.metadata.get("general.file_type"), "GGUF")
    return build_community_config(
        CommunityConfigSpec(
            inputs=inputs,
            device_id="LAB-WINDOWS-GPU-001" if mode == "cuda" else "LAB-WINDOWS-001",
            release=str(receipt.get("release", receipt.get("engine_release"))),
            manifest_path=str(receipt["runtime_library_manifest"]),
            display_name=f"{inputs.metadata.get('general.name') or Path(inputs.model.path).stem} {packing}",
            packing=packing,
            generation_overrides={"temperature": 0.0, "top_p": 1.0, "top_k": 0, "presence_penalty": 0.0},
            background_load="Windows desktop, remote display and benchmark operator; existing OS background activity remains; GPU sampling every second",
            ngl="999" if mode == "cuda" else "0",
            middle_args=("--log-verbosity", "4"),
            trailing_args=("--device", "CUDA" + str(inputs.selected["gpu_index"])) if mode == "cuda" else (),
            execution_overrides={
                "probe_prompt": "请只用中文回答：中国的首都是哪里？只回答城市名。",
                "warmup_prompt": "请只回答：准备就绪",
            },
            evidence_override={"parameter_evidence": [], "service_evidence": []},
        )
    )


def apply_recipe(config: JSONRecord, metadata: JSONRecord, context: int) -> None:
    maximum = metadata.get(str(metadata.get("general.architecture")) + ".context_length")
    if type(context) is not int or context not in _CS_CASES:
        raise PreparationError("context_unsupported")
    if type(maximum) is not int or maximum <= 0:
        raise PreparationError("model_context_unsupported")
    if maximum < context:
        raise PreparationError(
            "model_context_unsupported", details={"requested_context_size": context, "max_context_size": maximum}
        )
    config["conditions"].update(context_size=context, slots=1, cache_policy="disabled")
    config["generation"] = deepcopy(_CS_GENERATION)
    config["execution"].update(repeats=1, concurrency=1, warmup_count=0, order="fixed", require_fresh_process=False)
    engine = config["engine"]
    assert isinstance(engine, dict)
    engine["startup_args"] = replace_arguments(
        engine["startup_args"], {"-c": str(context), "--ctx-size": str(context)}
    )


def _startup_args(spec: CommunityConfigSpec, port: int, threads: int, context: int) -> list[str]:
    inp = spec.inputs
    return [
        "-m", inp.model.path, "-ngl", spec.ngl, "-t", str(threads), "-tb", str(threads),
        "-c", str(context), "-np", "1", "--host", "127.0.0.1", "--port", str(port),
        "--reasoning", inp.reasoning_mode, "--jinja", *spec.middle_args,
        "--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "--slots",
        *spec.trailing_args,
    ]


def _apply_optional_config_overrides(config: JSONRecord, spec: CommunityConfigSpec) -> None:
    if spec.execution_overrides:
        config["execution"].update(spec.execution_overrides)
    if spec.evidence_override is not None:
        config["evidence"] = spec.evidence_override
    if spec.service_rss_required:
        telemetry = config["telemetry"]
        assert isinstance(telemetry, dict)
        telemetry["service_rss_required"] = True
    if spec.environment is not None:
        conditions = config["conditions"]
        assert isinstance(conditions, dict)
        for key in ("profile", "macos_power_policy"):
            if spec.environment.get(key) is not None:
                conditions[key] = spec.environment[key]


def build_community_config(spec: CommunityConfigSpec) -> JSONRecord:
    inp = spec.inputs
    port = validate_port(inp.port)
    threads, context = inp.selected["threads"], inp.selected["context_size"]
    config: JSONRecord = {**deepcopy(CONFIG_DEFAULTS)}
    config.update(
        schema_version=3,
        bundle={"path": str(inp.bundle_path), "version": inp.bundle_version},
        device={"id": spec.device_id, "client_position": "same_host_native"},
        endpoint={"url": f"http://127.0.0.1:{port}", "server_pid": 1, "process_start_ticks": 1},
        engine={
            "adapter": "prism_llama_server_v1",
            "release": spec.release,
            "backend": inp.selected["mode"],
            "binary_path": inp.engine.path,
            "binary_sha256": inp.engine.sha256,
            "runtime_library_manifest": str(spec.manifest_path),
            "startup_args": _startup_args(spec, port, threads, context),
        },
        model={
            "display_name": spec.display_name,
            "repo": inp.repo,
            "revision": inp.revision or "local",
            "local_path": inp.model.path,
            "packing": spec.packing,
            "template_path": str(inp.template_path),
            "template_sha256": sha256(inp.template.encode()),
        },
        generation={
            "max_tokens": inp.max_tokens,
            "seed": 42,
            "seed_support": "supported",
            "reasoning_mode": inp.reasoning_mode,
            "min_p": 0.0,
            "repeat_penalty": 1.0,
            "stop": [],
            **spec.generation_overrides,
        },
        conditions={
            "context_size": context,
            "threads": threads,
            "threads_batch": threads,
            "slots": 1,
            "cache_policy": "disabled",
            "ac_online": True,
            "profile": "unknown",
            "governor": "unknown",
            "epp": "unknown",
            "allow_unknown_environment": True,
            "model_loaded": True,
            "background_load": spec.background_load,
        },
    )
    _apply_optional_config_overrides(config, spec)
    config["output"].update(
        root=str(inp.results),
        min_available_memory_bytes=inp.selected["min_available_memory_bytes"],
        min_disk_bytes=inp.selected["min_disk_bytes"],
    )
    return config
