"""Serial runner for an externally managed service, with durable request boundaries."""

from __future__ import annotations

import asyncio
import os
import time
from copy import deepcopy
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Protocol
from urllib.parse import urlsplit

from inferyard.adapters.prism import PrismAdapter
from inferyard.analysis.ledger import read_trial
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.config.bundle import require_review
from inferyard.config.loader import LoadedConfig
from inferyard.config.plan_inputs import validate_workload_inputs
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.engine_profiles import is_local
from inferyard.contracts.redaction import Redactor
from inferyard.contracts.validation import Document
from inferyard.errors import PreflightError
from inferyard.evidence.journal import TrialJournal, trial_inputs
from inferyard.evidence.storage import sha256_file, verify_manifest
from inferyard.evidence.trial_evidence import TrialEvidence
from inferyard.platforms.identity import (
    environment_snapshot, process_start_ticks, service_origin, static_preflight, verify_process,
)
from inferyard.platforms.startup_arguments import replace_arguments
from inferyard.platforms.telemetry import Sampler
from inferyard.provenance import tool_source_hash
from inferyard.registry import adapter_collector_id, adapter_factory, collector_factory
from inferyard.runtime.lock import HostLock


def _guard(config, files):
    if not all(item.unchanged() for item in files):
        raise PreflightError("identity_file_changed")
    if is_local(config):
        from inferyard.platforms.local_engines import verify_bound_service

        verify_bound_service(config, bound_files=files)
        return
    _, address, port = service_origin(config["endpoint"]["url"])
    verify_process(config, files[0], files[1], address, port, bound_files=files)


def transport_config(config, adapter):
    """Check the listener actually pinned by the adapter without changing frozen inputs."""
    origin = getattr(adapter, "origin", None)
    return {**config, "endpoint": {**config["endpoint"], "url": origin}} if isinstance(origin, str) else config


if TYPE_CHECKING:
    from collections.abc import Sequence

    from inferyard.adapters.prism import LlamaCppAdapter
    from inferyard.contracts.json_digest import JSONRecord
    from inferyard.platforms.identity import FileIdentity

    class BindingAdapter(Protocol):
        origin: str
        cache_protocol: str | None

        def seed_verified_binding(self, config: JSONRecord, service_binding: JSONRecord) -> None: ...
        async def verify_service(self, seconds: float) -> None: ...

    class PreflightFn(Protocol):
        def __call__(
            self,
            config: JSONRecord,
            *,
            diagnostic: bool = False,
            environment_policy: JSONRecord | None = None,
        ) -> tuple[JSONRecord, Sequence[FileIdentity]]: ...

    class AdapterFactory(Protocol):
        def __call__(
            self, origin: str, *, secret: str | None = None
        ) -> PrismAdapter | LlamaCppAdapter | BindingAdapter: ...

    class LockFactory(Protocol):
        def __call__(self) -> HostLock: ...

    class SamplerFactory(Protocol):
        def __call__(self, store: TrialJournal, config: JSONRecord) -> Sampler: ...

    class GuardFn(Protocol):
        def __call__(self, config: JSONRecord, files: Sequence[FileIdentity]) -> None: ...

    class ScorerFn(Protocol):
        def __call__(self, case: JSONRecord, answer: str, policy: JSONRecord, /) -> JSONRecord: ...

    class EnvironmentFn(Protocol):
        def __call__(self) -> JSONRecord: ...


@dataclass
class Dependencies:
    preflight: PreflightFn = static_preflight
    adapter: AdapterFactory = PrismAdapter
    lock: LockFactory = HostLock
    sampler: SamplerFactory = Sampler
    guard: GuardFn = _guard
    scorer: ScorerFn = score_case
    environment: EnvironmentFn = environment_snapshot


@dataclass(frozen=True, slots=True)
class RunOutcome:
    """Domain result of one serial run, before command presentation."""

    code: int
    run_id: str
    path: Path
    summary: dict | None
    reason: str
    observation: dict


def resolve_secret(config):
    key_name = config["endpoint"].get("api_key_env")
    secret = os.environ.get(key_name) if key_name else None
    if key_name and not secret:
        raise PreflightError("credential_reference_unavailable")
    return secret


def read_configuration_source(loaded):
    source = loaded.configuration_source()
    if source["data"] is not None:
        if source["media_type"] not in ("application/toml", "application/json"):
            raise PreflightError("configuration_source_media_type_invalid")
        try:
            source["data"].decode("utf-8")
        except UnicodeDecodeError as exc:
            raise PreflightError("configuration_source_utf8_invalid") from exc
    return source


def load_rerun(request) -> tuple[LoadedConfig, dict]:
    root = request.from_run
    if any("manifest_missing" in reason for reason in verify_manifest(root)):
        raise PreflightError("rerun_requires_sealed_source")
    metadata: dict = {}
    parent = read_trial(root, metadata=metadata)
    from inferyard.config.context_speed_profile import classify_verified_inputs

    if classify_verified_inputs(parent["plan"], parent["config"], parent["bundle"]):
        raise PreflightError("context_speed_requires_new_plan_and_batch")
    parent["service_drain"] = metadata.get("service_drain")
    if is_local(parent["config"]):
        parent["identity"] = metadata["identity"]
    config, bundle, meta = (deepcopy(parent[k]) for k in ("config", "bundle", "run"))
    if meta["execution_mode"] != "single" or meta["kind"] != "run":
        raise PreflightError("rerun_requires_single_run_source")
    new_start = process_start_ticks(request.server_pid)
    old_url, new_url = urlsplit(config["endpoint"]["url"]), urlsplit(request.endpoint_url)
    config["engine"]["startup_args"] = replace_arguments(
        config["engine"]["startup_args"],
        {"--host": new_url.hostname, "--port": str(new_url.port or (443 if new_url.scheme == "https" else 80))},
        expected_values={"--host": old_url.hostname},
    )
    config["endpoint"].update(url=request.endpoint_url, server_pid=request.server_pid, process_start_ticks=new_start)
    if is_local(config):
        from inferyard.runtime.batch_state import apply_local_binding

        if request.service_binding_path is None:
            raise PreflightError("local_engine_service_binding_required")
        apply_local_binding(config, request.service_binding_path)
    from inferyard.runtime.local_host import require_transition, same_process

    if same_process(parent["config"]["endpoint"], config["endpoint"]):
        raise PreflightError("rerun_requires_new_service")
    require_transition(parent, config, process_start_ticks, reason="rerun_requires_new_service")
    if getattr(request, "output_root", None):
        config["output"]["root"] = str(request.output_root.resolve())
    if getattr(request, "api_key_env", None):
        config["endpoint"]["api_key_env"] = request.api_key_env
    evidence = TrialEvidence(root)
    original = evidence.configuration_source()
    source = None
    if evidence.layout_version == 1:
        source = next((root / n for n in ("config.input.toml", "config.input.json") if (root / n).exists()), root / "config.frozen.json")
    return LoadedConfig(
        source, Document.parse("config", config), Document.parse("bundle", bundle),
        source_data=original["data"], source_media_type=original["media_type"],
        source_missing_reason=original["missing_reason"],
    ), parent


async def execute_async(request, dependencies: Dependencies | None = None):
    scoring_context, source_identity = ScoringContext(), tool_source_hash()
    loaded, parent = load_rerun(request) if request.from_run else (request.config, None)
    config, bundle = loaded.config.to_dict(), loaded.bundle.to_dict()
    if request.command == "run":
        from inferyard.bundles.registry import is_context_speed_bundle

        if is_context_speed_bundle(bundle):
            raise PreflightError("context_speed_requires_new_plan_and_batch")
    adapter_name = config["engine"]["adapter"]
    deps = dependencies or Dependencies(
        adapter=adapter_factory(adapter_name),
        sampler=collector_factory(adapter_collector_id(adapter_name)),
    )
    secret = resolve_secret(config)
    plan = compile_single_plan(loaded.config, loaded.bundle)
    started_at, trial_id = time.monotonic(), plan["trials"][0]["trial_id"]
    allowed_seconds = plan["experiment"]["budget"]["max_wall_seconds"]
    configuration_source = read_configuration_source(loaded)
    _, workload = trial_inputs(plan, trial_id, config, bundle, rerun_parent=parent)
    validate_workload_inputs(workload, config, bundle, experiment_profile=plan["experiment"].get("profile"))
    out_root = Path(config["output"]["root"])
    store = TrialJournal(
        out_root, plan, trial_id, config, bundle, redactor=Redactor([secret] if secret else []),
        rerun_parent=parent, diagnostic=request.diagnostic, kind=request.command,
        execution_mode="single", scoring_context=scoring_context, source_identity=source_identity,
        configuration_source=configuration_source, pre_encoded_config=loaded.config.to_bytes(),
        pre_encoded_bundle=loaded.bundle.to_bytes(),
    )
    if parent:
        store.observe("parent", {
            "run_id": parent["run"]["run_id"], "path": str(request.from_run),
            "manifest_sha256": sha256_file(request.from_run / "manifest.json"),
            "events_sha256": parent["events_sha256"],
        }, stage="prepare")
    from inferyard.runtime.trial_lifecycle import SingleProfile
    from inferyard.runtime.trial_runner import run_trial

    code, outcome, _ = await run_trial(
        plan, trial_id, loaded, out_root, parent=parent, diagnostic=request.diagnostic,
        recovery_confirm=request.recovery_confirm, recovery_note=request.recovery_note,
        dependencies=deps,
        profile=SingleProfile(
            store=store, kind=request.command, secret=secret, started_at=started_at,
            allowed_seconds=allowed_seconds, review=require_review,
            sleep=asyncio.sleep, monotonic=time.monotonic,
        ),
    )
    return code, RunOutcome(
        code=code, run_id=store.run_id, path=store.path,
        summary=outcome["summary"], reason=outcome["reason"], observation=outcome["observation"],
    )
