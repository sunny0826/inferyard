"""Shared PreparationError execution wrapper and preparation-domain command handlers."""

from __future__ import annotations

import sys

from inferyard.application.types import CommandRequest, CommandResult
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.provisioning.preparation_io import PreparationError


def _run_prepared(
    request, label: str, fn, *, success_status: str = "prepared", include_cause: bool = True,
    dedupe_cause: bool = False, catch_oserror: bool = False,
) -> tuple[int, CommandResult]:
    try:
        details = fn()
    except PreparationError as exc:
        suffix = ""
        if include_cause and isinstance(exc.details, dict):
            cause = exc.details.get("failure_cause")
            if cause and (not dedupe_cause or cause != exc.reason):
                suffix = f" ({cause})"
        print(f"{label}: {exc.reason}{suffix}", file=sys.stderr)
        status = "interrupted" if exc.code == 130 else "blocked" if exc.code == 2 else "error"
        return exc.code, CommandResult(
            request.command, status, limitations=(exc.reason,),
            details=exc.details if exc.details is not None else None,
        )
    except OSError:
        if not catch_oserror:
            raise
        print(f"{label}: io_error", file=sys.stderr)
        return 4, CommandResult(request.command, "error", limitations=("io_error",))
    return 0, CommandResult(request.command, success_status, "complete", details=details)


def _transfer_kw(
    request, *, timeout_attr: str | None = "engine_timeout_seconds", resume: bool = True, progress: bool = True
) -> dict:
    kw: dict = {"proxy_origin": getattr(request, "proxy_origin", None)}
    if progress:
        kw["progress_stream"] = getattr(request, "progress_stream", False)
    if resume:
        kw["resume"] = getattr(request, "resume_transfer", False)
    if timeout_attr is not None:
        kw["timeout_seconds"] = getattr(request, timeout_attr)
    return kw


def _polystrata_kw(request, *, include_family: bool = True) -> dict:
    kw = {
        "data_dir": getattr(request, "data_dir", None),
        "model": getattr(request, "polystrata_model", None),
        "context": getattr(request, "context_size", None),
        "backend": getattr(request, "polystrata_backend", None),
        "model_source": getattr(request, "polystrata_model_source", None),
        "gguf_path": getattr(request, "gguf_path", None),
    }
    if include_family:
        kw["family"] = getattr(request, "family", None)
    return kw


def execute_engine_prepare(request) -> tuple[int, CommandResult]:
    from inferyard.provisioning.engine_prepare import prepare

    return _run_prepared(
        request,
        "engine preparation failed",
        lambda: prepare(
            request.engine_source_url, request.out,
            expected_sha256=getattr(request, "expected_sha256", None),
            runtime_profile=getattr(request, "runtime_profile", None),
            runtime_url=getattr(request, "runtime_source_url", None),
            runtime_expected_sha256=getattr(request, "runtime_expected_sha256", None),
            runtime_sources=getattr(request, "runtime_sources", None), **_transfer_kw(request),
        ),
    )


def execute_engine_prepare_venv(request) -> tuple[int, CommandResult]:
    from inferyard.provisioning.managed_venv import prepare_managed_venv

    return _run_prepared(
        request,
        "engine venv preparation failed",
        lambda: prepare_managed_venv(
            request.out, family=request.family or "",
            packages=getattr(request, "venv_packages", None) or (),
            wheel_urls=getattr(request, "venv_wheel_urls", None) or (),
            python=getattr(request, "venv_python", None),
            version=getattr(request, "engine_version", None),
            release_id=getattr(request, "engine_release_id", None),
            build_id=getattr(request, "engine_build_id", None),
            upgrade=getattr(request, "upgrade_venv", False),
            **_transfer_kw(request, timeout_attr=None, resume=False),
        ),
        catch_oserror=True,
    )


def execute_engine_source(request) -> tuple[int, CommandResult]:
    from inferyard.provisioning.engine_source import acquire

    return _run_prepared(
        request, "engine acquisition failed",
        lambda: acquire(request.engine_source_url, request.out, **_transfer_kw(request)),
    )


def _resolve_acquire_source(raw: str, mirror: str | None) -> str:
    if raw.startswith(("http://", "https://")):
        return raw
    from inferyard.catalog.loader import artifact_urls, find_artifact, load_catalog

    found = find_artifact(load_catalog(), raw)
    if found is None:
        return raw
    artifact = found[1]
    urls = artifact_urls(artifact)
    if mirror == "modelscope" and urls["mirror_url"]:
        return urls["mirror_url"]
    if resolved := (urls["url"] or urls["mirror_url"]):
        return resolved
    ps = artifact.get("sources", {}).get("polystrata") if isinstance(artifact.get("sources"), dict) else None
    if isinstance(ps, dict) and ps.get("family") and ps.get("size"):
        raise ContractError(
            "model_source",
            f"catalog artifact {raw!r} uses PolyStrata acquisition; run "
            f"`inferyard model acquire-polystrata --family {ps['family']} --model {ps['size']} --installation <path>`",
        )
    return raw


def execute_model_source(request: CommandRequest) -> tuple[int, CommandResult]:
    from inferyard.provisioning.model_source_download import acquire

    source_url = _resolve_acquire_source(request.model_source_url, getattr(request, "model_mirror", None))
    return _run_prepared(
        request,
        "model acquisition failed",
        lambda: acquire(
            source_url, request.out, request.model_token_env,
            kind=getattr(request, "model_kind", "auto"),
            **_transfer_kw(request, timeout_attr="model_timeout_seconds"),
        ),
    )


def execute_model_resolve(request) -> tuple[int, CommandResult]:
    from inferyard.provisioning.model_resolve import resolve_model_url

    return _run_prepared(
        request,
        "model resolve failed",
        lambda: resolve_model_url(
            request.model_source_url,
            kind=getattr(request, "model_kind", "auto"),
            token_env=request.model_token_env,
            **_transfer_kw(request, timeout_attr="model_timeout_seconds", resume=False, progress=False),
        ),
        success_status="resolved",
    )


def execute_polystrata_model(request) -> tuple[int, CommandResult]:
    from inferyard.provisioning.polystrata_model_acquire import acquire_polystrata_model

    ps = _polystrata_kw(request)
    ps["family"] = ps["family"] or ""
    ps["model"] = ps["model"] or ""
    return _run_prepared(
        request,
        "PolyStrata model acquisition failed",
        lambda: acquire_polystrata_model(
            request.installation, **ps,
            **_transfer_kw(request, timeout_attr="model_timeout_seconds", resume=False),
        ),
        success_status="acquired",
        dedupe_cause=True,
    )


def execute_polystrata_prepare(request) -> tuple[int, CommandResult]:
    def _run():
        common = {
            "data_dir": getattr(request, "data_dir", None),
            "backend": getattr(request, "polystrata_backend", None),
            "source": getattr(request, "engine_source_url", None),
            "expected_sha256": getattr(request, "expected_sha256", None),
            "venv_python": getattr(request, "polystrata_python", None), **_transfer_kw(request),
        }
        if getattr(request, "polystrata_engine_only", False):
            from inferyard.provisioning.polystrata_engine_only import prepare_polystrata_engine_only

            return prepare_polystrata_engine_only(
                request.out,
                prebuilt_source=getattr(request, "polystrata_prebuilt_source", None),
                prebuilt_expected_sha256=getattr(request, "polystrata_prebuilt_expected_sha256", None),
                **common,
            )
        from inferyard.provisioning.polystrata_prepare import prepare_polystrata

        return prepare_polystrata(request.out, **(_polystrata_kw(request) | common))

    return _run_prepared(request, "PolyStrata preparation failed", _run, dedupe_cause=True)


def execute_strata_prepare(request) -> tuple[int, CommandResult]:
    from inferyard.provisioning.strata_terminal import prepare_strata

    return _run_prepared(
        request,
        "Strata preparation failed",
        lambda: prepare_strata(
            request.out, data_dir=getattr(request, "data_dir", None),
            terminal=getattr(request, "engine_source_url", None),
            expected_sha256=getattr(request, "expected_sha256", None),
            feed=getattr(request, "strata_feed", None),
            release_version=getattr(request, "strata_release_version", None),
            engine=not getattr(request, "strata_skip_engine", False), **_transfer_kw(request),
        ),
        dedupe_cause=True,
    )


def execute_serve(request) -> tuple[int, CommandResult]:
    def _run():
        if request.command != "serve prepare":
            raise PreparationError("invalid_input")
        from inferyard.config.serve_plan import prepare

        return prepare(request)

    return _run_prepared(request, "preparation failed", _run, include_cause=False)


def execute_community(request) -> tuple[int, CommandResult]:
    def _run():
        cmd = request.command
        if cmd == "init":
            from inferyard.config.community_workspace import initialize

            return initialize(request)
        if cmd == "runtime prepare":
            from inferyard.provisioning.engine_prepare import prepare_windows_runtime as prepare

            return prepare(request)
        if cmd == "config assets":
            from inferyard.config.community_workspace import prepare_assets as prepare

            return prepare(request)
        if cmd == "config describe":
            from inferyard.config.local_engines.binding import describe

            return describe(request)
        if cmd == "config create":
            is_local = request.installation is not None or (
                request.model_path is not None
                and request.benchmark_profile is None
                and request.preflight is None
                and getattr(request, "workspace", None) is None
            )
            if is_local:
                from inferyard.config.local_engines.candidate import create

                return create(request)
            if request.prompt_cache is not None:
                raise PreparationError("local_engine_installation_required")
            from inferyard.config.community_candidates import create

            return create(request)
        from inferyard.config.service_binding import prepare

        return prepare(request)

    return _run_prepared(request, "preparation failed", _run, include_cause=False)


def execute_progress(request) -> tuple[int, CommandResult]:
    from inferyard.application.workspace_progress import inspect_workspace

    try:
        details = inspect_workspace(
            request.workspace, results_root=request.results_root, reports_root=request.reports_root
        )
    except (
        PreparationError, ContractError, UnsupportedFormat, EvidenceError,
        OSError, ValueError, TypeError, KeyError, AttributeError, IndexError,
    ):
        print("progress blocked: workspace_artifact_unreadable", file=sys.stderr)
        return 2, CommandResult("progress", "blocked", limitations=("workspace_artifact_unreadable",))
    return 0, CommandResult("progress", "inspected", "complete", details=details)
