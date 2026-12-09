"""Provisioning, local engine, model, asset, serve and community command registration."""

from __future__ import annotations

from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.cli.commands import (
    add_engine_source, add_json_flag, add_out, add_polystrata_options, add_sub, add_transfer_options,
)
from inferyard.contracts.engine_profiles import LOCAL_FAMILIES

if TYPE_CHECKING:
    import argparse

    type _SubParsers = argparse._SubParsersAction[argparse.ArgumentParser]


def _add_engine_strata(actions: _SubParsers) -> None:
    ps = add_sub(
        actions, "prepare-polystrata", "engine prepare-polystrata",
        "run managed PolyStrata setup with preflight, streaming progress, and installation.json",
    )
    add_out(ps)
    ps.add_argument("--family")
    add_polystrata_options(ps)
    ps.add_argument("--python", dest="polystrata_python", help="explicit Python 3.10-3.13 executable to create PolyStrata's .venv")
    ps.add_argument("--source", dest="engine_source_url")
    ps.add_argument("--expected-sha256")
    ps.add_argument("--engine-only", dest="polystrata_engine_only", action="store_true", help="install or upgrade only PolyStrata runtime, .venv, and prebuilt strata-poly without downloading models")
    ps.add_argument("--prebuilt-source", dest="polystrata_prebuilt_source", help="prebuilt strata-poly archive URL or local path for --engine-only")
    ps.add_argument("--prebuilt-expected-sha256", dest="polystrata_prebuilt_expected_sha256", help="optional SHA-256 digest for --prebuilt-source")
    add_transfer_options(
        ps, timeout_dest="engine_timeout_seconds", timeout_default=3600,
        timeout_help="positive finite timeout in seconds for network and setup operations (default: 3600)",
        resume=True, resume_help="resume an incomplete PolyStrata setup or runtime download when present", progress=True,
    )

    st = add_sub(
        actions, "prepare-strata", "engine prepare-strata",
        "install the official Strata Terminal with checksum, signed-feed check, and installation.json",
    )
    add_out(st)
    st.add_argument("--data-dir", dest="data_dir", type=Path)
    st.add_argument("--terminal", dest="engine_source_url", help="Strata Terminal archive URL or local path")
    st.add_argument("--expected-sha256")
    st.add_argument("--feed", dest="strata_feed", help="signed Strata release feed folder URL")
    st.add_argument("--release-version", dest="strata_release_version", help="Strata release tag the Terminal belongs to")
    st.add_argument("--skip-engine", dest="strata_skip_engine", action="store_true", help="install only the Terminal without the q4_lite engine component")
    add_transfer_options(
        st, timeout_dest="engine_timeout_seconds", timeout_default=3600,
        timeout_help="positive finite timeout in seconds for network and setup operations (default: 3600)",
        resume=True, resume_help="reuse an extracted Terminal that matches the expected checksum", progress=True,
    )


def _add_engine_venv_and_inspect(actions: _SubParsers) -> None:
    venv = add_sub(
        actions, "prepare-venv", "engine prepare-venv",
        "create or upgrade a managed Python venv engine with installation.json and receipt",
    )
    venv.add_argument("--family", choices=("mlx-lm", "vllm", "omlx"), required=True)
    add_out(venv)
    venv.add_argument("--package", action="append", dest="venv_packages", help="package requirement passed to `uv pip install` (repeatable)")
    venv.add_argument("--wheel-url", action="append", dest="venv_wheel_urls", help="wheel URL or local wheel path passed to `uv pip install` (repeatable)")
    venv.add_argument("--python", dest="venv_python", default="3.12", help="Python version or interpreter passed to `uv venv` (default: 3.12)")
    venv.add_argument("--version", dest="engine_version", help="optional explicit version fallback recorded in the managed engine receipt")
    venv.add_argument("--release-id", dest="engine_release_id", help="optional catalog release identifier recorded in the managed engine receipt")
    venv.add_argument("--build-id", dest="engine_build_id", help="optional catalog build identifier recorded in the managed engine receipt")
    venv.add_argument("--upgrade", dest="upgrade_venv", action="store_true", help="upgrade an existing managed venv engine directory in place")
    add_transfer_options(venv, progress=True, progress_help="emit single-line JSON installation progress events on stderr")

    add_engine_source(add_sub(actions, "check", "engine check", "read-only engine or installation.json verification; runs --version (30s); no writes"))

    detect = add_sub(actions, "detect", "engine detect", "read-only detection of local engine binaries and Python venvs")
    detect.add_argument("--extra-path", action="append", dest="extra_paths", type=Path, help="additional executable, venv, or directory to inspect")

    init = add_sub(actions, "init-installation", "engine init-installation", "generate and validate a local-engine-installation.v1 JSON file")
    init.add_argument("--family", choices=LOCAL_FAMILIES, required=True)
    init.add_argument("--executable", type=Path, required=True)
    add_out(init)
    init.add_argument("--working-directory", type=Path)
    init.add_argument("--runtime-root", action="append", dest="runtime_roots", type=Path)
    init.add_argument("--data-dir", type=Path)


def _add_engine(commands: _SubParsers) -> None:
    actions = commands.add_parser(
        "engine", help="acquire one pinned engine archive or verify a local engine read-only"
    ).add_subparsers(required=True)

    acq = add_sub(actions, "acquire", "engine acquire", "download one engine file from a URL")
    acq.add_argument("--source", dest="engine_source_url", required=True)
    add_out(acq)
    add_transfer_options(acq, timeout_dest="engine_timeout_seconds", resume=True, progress=True)

    prep = add_sub(actions, "prepare", "engine prepare", "download, verify, and unpack one engine archive into a new directory")
    prep.add_argument("--source", dest="engine_source_url", required=True)
    add_out(prep)
    prep.add_argument("--expected-sha256")
    prep.add_argument("--profile", dest="runtime_profile")
    prep.add_argument("--runtime-source", dest="runtime_source_url", action="append")
    prep.add_argument("--runtime-expected-sha256", action="append")
    add_transfer_options(prep, timeout_dest="engine_timeout_seconds", resume=True, progress=True)

    _add_engine_strata(actions)
    _add_engine_venv_and_inspect(actions)


def _add_model(commands: _SubParsers) -> None:
    actions = commands.add_parser(
        "model", help="resolve or acquire pinned remote GGUF, .ninfer, or directory models"
    ).add_subparsers(required=True)

    for name, verb, timeout, has_out, help_text in (
        ("acquire", "acquire", 1800, True, "download a pinned Hugging Face or ModelScope GGUF, .ninfer, or directory model"),
        ("resolve", "resolve", 30, False, "resolve one HF/ModelScope GGUF, .ninfer, or directory URL to a pinned revision"),
    ):
        sub = add_sub(actions, name, f"model {name}", help_text)
        sub.add_argument("--source", dest="model_source_url", required=True)
        if has_out:
            add_out(sub)
            sub.add_argument("--mirror", dest="model_mirror", choices=("huggingface", "modelscope"), help="preferred mirror when --source is a catalog artifact id")
        sub.add_argument("--token-env", dest="model_token_env", help="environment variable name only")
        add_transfer_options(sub, timeout_dest="model_timeout_seconds", timeout_default=timeout, resume=has_out, progress=has_out)
        sub.add_argument("--kind", dest="model_kind", choices=("auto", "gguf", "ninfer", "directory"), default="auto", help=f"model format to {verb} (default: auto)")

    ps = add_sub(actions, "acquire-polystrata", "model acquire-polystrata", "acquire a PolyStrata Pack model using an installed PolyStrata engine")
    ps.add_argument("--installation", type=Path, required=True)
    ps.add_argument("--family", required=True)
    add_polystrata_options(ps, model_required=True)
    add_transfer_options(
        ps, timeout_dest="model_timeout_seconds", timeout_default=3600,
        timeout_help="positive finite timeout in seconds (default: 3600)", progress=True,
    )


def _add_community_assets_serve(commands) -> None:
    scan = add_sub(
        commands.add_parser("assets", help="inspect local model and engine assets read-only").add_subparsers(required=True),
        "scan", "assets scan", "scan local model and engine directories",
    )
    scan.add_argument("--models-root", action="append", type=Path, dest="models_roots")
    scan.add_argument("--engine-root", action="append", type=Path, dest="engine_roots")
    scan.add_argument("--include-engine-meta", action="store_true", dest="include_engine_meta", help="include normalized family, version, distribution, and managed metadata for engines")

    serve = add_sub(
        commands.add_parser("serve", help="prepare standalone local model serving plans").add_subparsers(required=True),
        "prepare", "serve prepare", "generate serve-plan.json for starting a local OpenAI-compatible model service",
    )
    serve.add_argument("--model", dest="model_path", type=Path, required=True)
    add_engine_source(serve)
    serve.add_argument("--context-size", type=int, required=True)
    serve.add_argument("--port", type=int, default=48857)
    add_out(serve)
    add_json_flag(serve)

    init = commands.add_parser("init", help="export an offline starter workspace into a new directory")
    add_out(init)
    init.add_argument("--bundle", dest="community_bundles", action="append", default=None, help="registered bundle name or local bundle JSON path (repeatable); omit for default bundles")

    rt = add_sub(
        commands.add_parser("runtime", help="prepare existing, pinned local engine archives").add_subparsers(required=True),
        "prepare", "runtime prepare", "Windows only: verify/extract local archives; runs --version (10s); no download",
    )
    rt.add_argument("--profile", dest="runtime_profile", required=True)
    rt.add_argument("--archive", type=Path, required=True)
    rt.add_argument("--runtime-archive", type=Path)
    add_out(rt)

    cfg_actions = commands.add_parser("config", help="prepare assets, create candidates or bind a service").add_subparsers(required=True)

    cfg_assets = add_sub(cfg_actions, "assets", "config assets", "Linux: export GGUF template and local file identities")
    cfg_assets.add_argument("--model", dest="model_path", type=Path, required=True)
    cfg_assets.add_argument("--engine", dest="engine_path", type=Path, required=True)
    add_out(cfg_assets)

    create = add_sub(cfg_actions, "create", "config create", "create an unbound candidate from an explicit local installation or legacy engine")
    create.add_argument("--profile", dest="benchmark_profile", choices=("context-speed",))
    create.add_argument("--context-size", type=int)
    create.add_argument("--workspace", type=Path)
    create.add_argument("--preflight", type=Path)
    create.add_argument("--bundle", dest="bundle_paths", action="append", type=Path, required=True, help="bundle JSON path or registered name (repeatable with matching --out)")
    create.add_argument("--results", dest="output_root", type=Path)
    add_engine_source(create)
    create.add_argument("--model", dest="model_path", type=Path)
    create.add_argument("--served-model")
    create.add_argument("--max-tokens", type=int)
    create.add_argument("--timeout-seconds", type=float)
    create.add_argument("--prompt-cache", choices=("disabled",), help="llama.cpp only: freeze engine.tuning.prompt_cache and send cache_prompt=false")
    create.add_argument("--reasoning-mode", choices=("off", "on"), help="freeze thinking mode (generation.reasoning_mode: off or on)")
    create.add_argument("--service-pid", dest="server_pid", type=int)
    create.add_argument("--out", dest="out_paths", action="append", type=Path, required=True, help="candidate output directory (repeatable, one per --bundle)")
    create.add_argument("--port", type=int, default=48857)
    create.add_argument("--model-repo", help="repository declaration (default: local, or source record)")
    create.add_argument("--model-revision")
    create.add_argument("--model-source", dest="model_source_record", type=Path, help="explicit source.json; checked against the selected local file")

    bind = add_sub(cfg_actions, "bind", "config bind", "bind an already running external service without requests")
    bind.add_argument("--candidate", type=Path, required=True)
    bind.add_argument("--pid", dest="server_pid", type=int, required=True)
    bind.add_argument("--endpoint", dest="endpoint_url", required=True)
    add_out(bind)

    add_sub(cfg_actions, "describe", "config describe", "describe a frozen local engine candidate").add_argument("--candidate", type=Path, required=True)


def _add_catalog(commands: _SubParsers) -> None:
    actions = commands.add_parser(
        "catalog", help="query, recommend, verify, refresh, and curate the unified model catalog"
    ).add_subparsers(required=True)

    for sub_name, help_text in (
        ("list", "list curated model families evaluated against hardware"),
        ("recommend", "compute hardware-aware spotlight and 5-tier model recommendations"),
    ):
        sub = add_sub(actions, sub_name, f"catalog {sub_name}", help_text)
        sub.add_argument("--intent", dest="catalog_intent", choices=("all", "balanced", "coding", "fast", "quality", "long_context"), default="all")
        sub.add_argument("--curation", dest="catalog_curation", choices=("all", "verified", "pending"), default="all")
        sub.add_argument("--engine", dest="catalog_engine", default="all")
        sub.add_argument("--only-compatible", dest="catalog_only_compatible", action="store_true")
        sub.add_argument("--hardware-json", dest="catalog_hardware_json", type=Path)
        sub.add_argument("--models-dir", dest="catalog_models_dir", type=Path)

    verify = add_sub(actions, "verify", "catalog verify", "validate root models/ catalog schema, pinned revisions, and evidence refs")
    verify.add_argument("--models-dir", dest="catalog_models_dir", type=Path)

    refresh = add_sub(actions, "refresh", "catalog refresh", "fetch and validate remote catalog.bundle.json into local cache")
    refresh.add_argument("--url", dest="catalog_url", required=True)
    refresh.add_argument("--expected-sha256", dest="expected_sha256")
    refresh.add_argument("--proxy-origin", dest="proxy_origin")

    pending = add_sub(actions, "pending", "catalog pending", "list L1 pending artifacts missing verified benchmark evidence")
    pending.add_argument("--platform", dest="catalog_platform", choices=("Darwin", "Windows", "Linux"))
    pending.add_argument("--suite", dest="catalog_suite", default="zh-core")
    pending.add_argument("--models-dir", dest="catalog_models_dir", type=Path)

    plan_m = add_sub(actions, "plan-matrix", "catalog plan-matrix", "generate a matrix_plan JSON and acquire list for compatible L1 pending models")
    plan_m.add_argument("--node", dest="catalog_node")
    plan_m.add_argument("--hardware-json", dest="catalog_hardware_json", type=Path)
    plan_m.add_argument("--assets-json", dest="catalog_assets_json", type=Path)
    plan_m.add_argument("--suite", dest="catalog_suite", default="zh-core")
    plan_m.add_argument("--reasoning-mode", choices=("off", "on"), default="off")
    plan_m.add_argument("--out", type=Path)
    plan_m.add_argument("--models-dir", dest="catalog_models_dir", type=Path)

    imp = add_sub(actions, "import-evidence", "catalog import-evidence", "import verified benchmark results from matrix-summary.json or studio.json")
    imp.add_argument("--report", dest="catalog_report", type=Path, required=True)
    imp.add_argument("--artifact-id", dest="catalog_artifact_id")
    imp.add_argument("--models-dir", dest="catalog_models_dir", type=Path)

    add_e = add_sub(actions, "add", "catalog add", "resolve an HF/ModelScope URL (auto-probing ModelScope mirrors) and append an L1 pending model entry")
    add_e.add_argument("--source", dest="model_source_url", required=True)
    add_e.add_argument("--mirror-source", dest="catalog_mirror_source_url", help="optional complementary HuggingFace/ModelScope mirror URL to pin alongside --source")
    add_e.add_argument("--no-mirror-probe", dest="catalog_no_mirror_probe", action="store_true", help="skip automatic ModelScope mirror probing when --source is a HuggingFace URL")
    add_e.add_argument("--model", dest="catalog_model_id", required=True)
    add_e.add_argument("--artifact-id", dest="catalog_artifact_id")
    add_e.add_argument("--title", dest="catalog_title")
    add_e.add_argument("--engine", dest="catalog_engine", default="llama-cpp")
    add_e.add_argument("--quantization", dest="catalog_quantization", default="")
    add_e.add_argument("--summary-en", dest="catalog_summary_en", default="")
    add_e.add_argument("--summary-zh", dest="catalog_summary_zh", default="")
    add_e.add_argument("--token-env", dest="model_token_env")
    add_e.add_argument("--proxy-origin", dest="proxy_origin")
    add_e.add_argument("--models-dir", dest="catalog_models_dir", type=Path)


def add_commands(commands: _SubParsers) -> None:
    _add_engine(commands)
    _add_model(commands)
    _add_catalog(commands)
    _add_community_assets_serve(commands)
