"""The existing macOS preparation recipe, independent of repository paths."""

from pathlib import Path

from inferyard.config.community_candidates import build_community_config


def build_config(
    current,
    model,
    metadata,
    template,
    template_path,
    manifest_path,
    engine,
    release,
    bundle_path,
    bundle_version,
    results,
    environment,
    *,
    repo="local",
    revision=None,
    port=48857,
    max_tokens=512,
    reasoning_mode="off",
):
    return build_community_config(
        current,
        model,
        template,
        template_path,
        engine,
        device_id="LAB-MACOS-001",
        release=release,
        manifest_path=manifest_path,
        display_name=metadata.get("general.name") or Path(model.path).stem,
        packing=next(
            (name for name in ("PTQ1_0", "PQ2_0") if name in Path(model.path).name), "GGUF"
        ),
        bundle_path=bundle_path,
        bundle_version=bundle_version,
        results=results,
        generation_overrides={"temperature": 0.7, "top_p": 0.8, "top_k": 20, "presence_penalty": 1.5},
        background_load="macOS desktop; recheck actual load before freezing a trial",
        ngl="99" if current["mode"] == "metal" else "0",
        middle_args=[
            "--chat-template-kwargs",
            '{"enable_thinking":true}' if reasoning_mode == "on" else '{"enable_thinking":false}',
        ],
        service_rss_required=True,
        environment=environment,
        repo=repo,
        revision=revision,
        port=port,
        max_tokens=max_tokens,
        reasoning_mode=reasoning_mode,
    )
