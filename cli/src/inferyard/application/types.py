"""Shared application requests and results, independent of CLI presentation."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from inferyard.config.loader import LoadedConfig


@dataclass(frozen=True, slots=True)
class CommandRequest:
    command: str
    config: LoadedConfig | None = None
    from_run: Path | None = None
    run: Path | None = None
    left: Path | None = None
    right: Path | None = None
    out: Path | None = None
    diagnostic: bool = False
    endpoint_url: str | None = None
    server_pid: int | None = None
    output_root: Path | None = None
    api_key_env: str | None = None
    recovery_confirm: str | None = None
    recovery_note: str | None = None
    experiment: Path | None = None
    dry_run: bool = False
    catalogue_kind: str | None = None
    frozen_plan: Path | None = None
    matrix_plan: Path | None = None
    workload_id: str | None = None
    handoff_note: str | None = None
    service_binding_path: Path | None = None
    trial_id: str | None = None
    tolerance_ratio: float | None = None
    max_wall_seconds: float | None = None
    comparison_mode: str | None = None
    filter_spec: Path | None = None
    report_runs: list[Path] | None = None
    left_runs: list[Path] | None = None
    right_runs: list[Path] | None = None
    left_configs: list[Path] | None = None
    right_configs: list[Path] | None = None
    bundles: list[str] | None = None
    comparison_experiment_id: str | None = None
    analysis_path: Path | None = None
    scorer_id: str | None = None
    revision_reason: str | None = None
    length_spec: Path | None = None
    target_run: Path | None = None
    common_observer: bool = False
    boundary_observer: bool = False
    first_event_tolerance_ratio: float | None = None
    engine_rate_tolerance_ratio: float | None = None
    block_gap_tolerance_ms: float | None = None
    left_overhead: Path | None = None
    right_overhead: Path | None = None
    extension_spec: Path | None = None
    models_roots: list[Path] | None = None
    no_models_roots: bool = False
    disk_path: Path | None = None
    engine_roots: list[Path] | None = None
    include_engine_meta: bool = False
    extra_paths: list[Path] | None = None
    family: str | None = None
    executable: Path | None = None
    working_directory: Path | None = None
    runtime_roots: list[Path] | None = None
    models_root: Path | None = None
    data_dir: Path | None = None
    model_path: Path | None = None
    fit_engines: list[str] | None = None
    fit_engine: str | None = None
    fit_prompts: Path | None = None
    fit_served_model: str | None = None
    fit_max_tokens: int = 128
    fit_timeout: float = 60.0
    fit_repetitions: int = 1
    fit_min_memory_mib: int = 512
    fit_lms_path: Path | None = None
    fit_models_root: Path | None = None
    fit_memory_stop_override_reason: str | None = None
    source_roots: list[str] | None = None
    community_bundle: str | None = None
    community_bundles: list[str] | None = None
    bundle_target: Path | None = None
    benchmark_profile: str | None = None
    context_size: int | None = None
    preset: str | None = None
    batch: Path | None = None
    runtime_profile: str | None = None
    archive: Path | None = None
    runtime_archive: Path | None = None
    installation: Path | None = None
    served_model: str | None = None
    max_tokens: int | None = None
    timeout_seconds: float | None = None
    engine_path: Path | None = None
    runtime_receipt: Path | None = None
    preflight: Path | None = None
    bundle_path: Path | None = None
    bundle_paths: list[Path] | None = None
    out_paths: list[Path] | None = None
    candidate: Path | None = None
    model_repo: str | None = None
    model_revision: str | None = None
    port: int | None = None
    model_source_url: str | None = None
    model_token_env: str | None = None
    model_kind: str = "auto"
    model_timeout_seconds: float = 1800
    model_source_record: Path | None = None
    engine_source_url: str | None = None
    expected_sha256: str | None = None
    runtime_source_url: str | list[str] | None = None
    runtime_expected_sha256: str | list[str] | None = None
    runtime_sources: list[dict | str] | None = None
    engine_timeout_seconds: float = 1800
    polystrata_model: str | None = None
    polystrata_backend: str | None = None
    polystrata_model_source: str | None = None
    polystrata_python: str | None = None
    polystrata_engine_only: bool = False
    polystrata_prebuilt_source: str | None = None
    polystrata_prebuilt_expected_sha256: str | None = None
    strata_feed: str | None = None
    strata_release_version: str | None = None
    strata_skip_engine: bool = False
    venv_packages: list[str] | None = None
    venv_wheel_urls: list[str] | None = None
    venv_python: str | None = None
    engine_version: str | None = None
    engine_release_id: str | None = None
    engine_build_id: str | None = None
    upgrade_venv: bool = False
    gguf_path: Path | None = None
    progress_stream: bool = False
    resume_transfer: bool = False
    proxy_origin: str | None = None
    protect_pids: list[int] | None = None
    workspace: Path | None = None
    results_root: Path | None = None
    reports_root: Path | None = None
    prompt_cache: str | None = None
    reasoning_mode: str | None = None
    hubs: list[str] | None = None
    code: str | None = None
    ca_sha256: str | None = None
    discover_port: int | None = None
    state_dir: Path | None = None
    no_autostart: bool = False
    source_hint: str | None = None
    model_mirror: str | None = None
    catalog_intent: str | None = None
    catalog_curation: str | None = None
    catalog_engine: str | None = None
    catalog_only_compatible: bool = False
    catalog_hardware_json: Path | None = None
    catalog_assets_json: Path | None = None
    catalog_models_dir: Path | None = None
    catalog_url: str | None = None
    catalog_platform: str | None = None
    catalog_suite: str | None = None
    catalog_node: str | None = None
    catalog_report: Path | None = None
    catalog_artifact_id: str | None = None
    catalog_model_id: str | None = None
    catalog_mirror_source_url: str | None = None
    catalog_no_mirror_probe: bool = False
    catalog_title: str | None = None
    catalog_quantization: str | None = None
    catalog_summary_en: str | None = None
    catalog_summary_zh: str | None = None


@dataclass(frozen=True, slots=True)
class CommandResult:
    command: str
    status: str
    completeness: str = "incomplete"
    run_id: str | None = None
    evidence_dir: str | None = None
    limitations: tuple[str, ...] = ()
    details: dict | None = None


Handler = Callable[[CommandRequest], tuple[int, CommandResult]]
