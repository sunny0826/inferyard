"""The existing Windows recommendation recipe, with explicit caller-owned paths."""

from pathlib import Path

from inferyard.config.community_candidates import build_community_config

_GGUF_PACKING = {15: "Q4_K_M", 7: "Q8_0", 0: "F32", 1: "F16"}


def build_config(
    selected,
    model,
    metadata,
    template,
    template_path,
    engine,
    receipt,
    bundle_path,
    bundle_version,
    results,
    *,
    repo="local",
    revision=None,
    port=48857,
    max_tokens=512,
    reasoning_mode="off",
):
    mode = selected["mode"]
    packing = _GGUF_PACKING.get(metadata.get("general.file_type"), "GGUF")
    return build_community_config(
        selected,
        model,
        template,
        template_path,
        engine,
        device_id="LAB-WINDOWS-GPU-001" if mode == "cuda" else "LAB-WINDOWS-001",
        release=receipt.get("release", receipt.get("engine_release")),
        manifest_path=receipt["runtime_library_manifest"],
        display_name=(metadata.get("general.name") or Path(model.path).stem) + " " + packing,
        packing=packing,
        bundle_path=bundle_path,
        bundle_version=bundle_version,
        results=results,
        generation_overrides={"temperature": 0.0, "top_p": 1.0, "top_k": 0, "presence_penalty": 0.0},
        background_load=(
            "Windows desktop, remote display and benchmark operator; "
            "existing OS background activity remains; GPU sampling every second"
        ),
        ngl="999" if mode == "cuda" else "0",
        middle_args=["--log-verbosity", "4"],
        trailing_args=["--device", "CUDA" + str(selected["gpu_index"])] if mode == "cuda" else [],
        execution_overrides={
            "probe_prompt": "请只用中文回答：中国的首都是哪里？只回答城市名。",
            "warmup_prompt": "请只回答：准备就绪",
        },
        evidence_override={"parameter_evidence": [], "service_evidence": []},
        repo=repo,
        revision=revision,
        port=port,
        max_tokens=max_tokens,
        reasoning_mode=reasoning_mode,
    )
