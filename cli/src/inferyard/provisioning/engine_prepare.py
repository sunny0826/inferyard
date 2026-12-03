"""Download, verify, and unpack one engine archive or standalone binary into a new tree."""

from datetime import UTC, datetime
import os
from pathlib import Path
import shutil
import tempfile
from types import SimpleNamespace

from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning import runtime_profiles, windows_runtime_prepare
from inferyard.provisioning.acquire_errors import classify_os_error, failure_details
from inferyard.provisioning.engine_source import DEFINITION, PARSER, parse_engine_source
from inferyard.provisioning.engine_source_download import (
    _timeout,
    download_to_stream,
    run_with_client,
    validate_sha256,
)
from inferyard.provisioning.linux_cuda_runtime import (
    RuntimeArchiveSpec,
    install_runtime_shared_libs,
    known_archive_bytes,
    normalize_runtime_specs,
    runtime_part_names,
    scan_runtime_shared_libs,
)
from inferyard.provisioning.managed_engine_receipt import (
    MANAGED_BINARY_INSTALL_MODE,
    MANAGED_ENGINE_RECEIPT_NAME,
    infer_managed_version,
    write_managed_engine_receipt,
)
from inferyard.provisioning.preparation_io import (
    PreparationError,
    new_path,
    require_platform,
)
from inferyard.provisioning.runtime_archive import (
    ENGINE_BINARIES,
    NINFER_BINARIES,
    extract_tar,
    extract_zip,
    install_binary,
)
from inferyard.provisioning.transfer_progress import (
    ProgressEmitter,
    download_resumable_part,
    open_output_directory,
)


def _archive_kind(filename):
    lower = filename.lower()
    if lower.endswith((".tar.gz", ".tgz")):
        return "tar_gz"
    if lower.endswith(".zip"):
        return "zip"
    if filename in ENGINE_BINARIES:
        return "binary"
    raise PreparationError("engine_binary_missing")


def _validate_runtime_profile(
    runtime_profile, runtime_specs: list[RuntimeArchiveSpec], expected_sha256
):
    require_platform(("Windows", "x64"))
    profile, _ = runtime_profiles.load_profile(runtime_profile)
    has_runtime_url = bool(runtime_specs)
    if profile["mode"] == "cuda" and not has_runtime_url:
        raise PreparationError("runtime_archive_required")
    if profile["mode"] == "cpu" and has_runtime_url:
        raise PreparationError("runtime_archive_forbidden")
    by_role = {archive["role"]: archive for archive in profile["archives"]}
    if expected_sha256 is not None and expected_sha256 != by_role["engine"]["sha256"]:
        raise PreparationError(
            "engine_checksum_mismatch",
            details=failure_details("verify", "engine_checksum_mismatch"),
        )
    if (
        runtime_specs
        and runtime_specs[0].expected_sha256 is not None
        and "runtime" in by_role
        and runtime_specs[0].expected_sha256 != by_role["runtime"]["sha256"]
    ):
        raise PreparationError(
            "engine_checksum_mismatch",
            details=failure_details("verify", "engine_checksum_mismatch"),
        )
    return profile


def _resolve_combined_total(
    engine_known: int | None, runtime_specs: list[RuntimeArchiveSpec]
) -> int | None:
    if not runtime_specs or engine_known is None or engine_known <= 0:
        return None
    rt_known = [spec.known_bytes for spec in runtime_specs]
    if all(isinstance(b, int) and b > 0 for b in rt_known):
        return engine_known + sum(b for b in rt_known if b is not None)
    return None


def _download_staged(
    client,
    url,
    path,
    expected_sha256,
    *,
    emitter=None,
    base_offset=0,
    combined_total=None,
    use_file_total=True,
):
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("wb") as stream:
        size, digest = download_to_stream(
            client,
            url,
            stream,
            expected_sha256=expected_sha256,
            emitter=emitter,
            base_offset=base_offset,
            combined_total=combined_total,
            use_file_total=use_file_total,
        )
        stream.flush()
        os.fsync(stream.fileno())
    return size, digest


def _stage_resumable_archives(
    source,
    out,
    *,
    expected_sha256,
    runtime_specs: list[RuntimeArchiveSpec],
    client,
    emitter,
    combined_total,
):
    use_file_total = not bool(runtime_specs)
    part_name = source.filename + ".part"
    rt_part_names = runtime_part_names(part_name, runtime_specs)
    allowed_parts = {part_name, *rt_part_names}
    output = open_output_directory(
        out,
        resume=True,
        allowed_parts=allowed_parts,
        final_names={
            "engine-prepare.json",
            "runtime-receipt.json",
            "installation.json",
            MANAGED_ENGINE_RECEIPT_NAME,
            source.filename,
            *ENGINE_BINARIES,
        },
    )
    runtime_records: list[dict] = []
    try:
        engine_bytes, engine_sha256 = download_resumable_part(
            client,
            source.download_url,
            output,
            part_name,
            incomplete_reason="engine_acquire_incomplete",
            resume=True,
            expected_sha256=expected_sha256,
            emitter=emitter,
            base_offset=0,
            combined_total=combined_total,
            use_file_total=use_file_total,
        )
        if combined_total is None:
            combined_total = _resolve_combined_total(engine_bytes, runtime_specs)
        offset = engine_bytes
        for spec, rt_part in zip(runtime_specs, rt_part_names, strict=True):
            rt_bytes, rt_sha = download_resumable_part(
                client,
                spec.source.download_url,
                output,
                rt_part,
                incomplete_reason="engine_acquire_incomplete",
                resume=True,
                expected_size=spec.known_bytes,
                expected_sha256=spec.expected_sha256,
                emitter=emitter,
                base_offset=offset,
                combined_total=combined_total,
                use_file_total=use_file_total,
            )
            offset += rt_bytes
            runtime_records.append(
                {"source_url": spec.source.url, "bytes": rt_bytes, "sha256": rt_sha}
            )
    except PreparationError as exc:
        if exc.reason == "engine_checksum_mismatch":
            try:
                os.rmdir(output.path)
            except OSError:
                pass
        raise
    staging = Path(tempfile.mkdtemp(prefix=".engine-prepare-", dir=out.parent))
    try:
        archive_path = staging / "engine" / source.filename
        archive_path.parent.mkdir(parents=True, exist_ok=True)
        os.rename(output.path / part_name, archive_path)
        runtime_archive_paths: list[Path] = []
        for idx, (spec, rt_part) in enumerate(zip(runtime_specs, rt_part_names, strict=True)):
            rt_path = staging / f"runtime_{idx:02d}" / spec.source.filename
            rt_path.parent.mkdir(parents=True, exist_ok=True)
            os.rename(output.path / rt_part, rt_path)
            runtime_archive_paths.append(rt_path)
        os.rmdir(output.path)
    except BaseException:
        shutil.rmtree(staging, ignore_errors=True)
        raise
    return staging, archive_path, runtime_archive_paths, runtime_records, engine_bytes, engine_sha256


def _prepare_loaded(
    source,
    out,
    *,
    kind,
    expected_sha256,
    runtime_profile,
    runtime_specs: list[RuntimeArchiveSpec],
    profile_info,
    client,
    emitter,
    resume,
):
    combined_total = None
    effective_sha256 = expected_sha256
    effective_specs = list(runtime_specs)
    if profile_info is not None:
        by_role = {archive["role"]: archive for archive in profile_info["archives"]}
        combined_total = sum(archive["bytes"] for archive in profile_info["archives"])
        if effective_sha256 is None:
            effective_sha256 = by_role["engine"]["sha256"]
        if effective_specs and effective_specs[0].expected_sha256 is None and "runtime" in by_role:
            effective_specs[0] = RuntimeArchiveSpec(
                source=effective_specs[0].source,
                expected_sha256=by_role["runtime"]["sha256"],
                known_bytes=by_role["runtime"]["bytes"],
            )
    if combined_total is None and effective_specs:
        combined_total = _resolve_combined_total(known_archive_bytes(source.url), effective_specs)
    use_file_total = not bool(effective_specs)
    if resume:
        (
            staging,
            archive_path,
            runtime_archive_paths,
            runtime_records,
            engine_bytes,
            engine_sha256,
        ) = _stage_resumable_archives(
            source,
            out,
            expected_sha256=effective_sha256,
            runtime_specs=effective_specs,
            client=client,
            emitter=emitter,
            combined_total=combined_total,
        )
    else:
        staging = Path(tempfile.mkdtemp(prefix=".engine-prepare-", dir=out.parent))
        archive_path = staging / "engine" / source.filename
        runtime_archive_paths = []
        runtime_records = []
    try:
        if not resume:
            engine_bytes, engine_sha256 = _download_staged(
                client,
                source.download_url,
                archive_path,
                expected_sha256,
                emitter=emitter,
                base_offset=0,
                combined_total=combined_total,
                use_file_total=use_file_total,
            )
            if combined_total is None:
                combined_total = _resolve_combined_total(engine_bytes, effective_specs)
            offset = engine_bytes
            for idx, spec in enumerate(effective_specs):
                rt_path = staging / f"runtime_{idx:02d}" / spec.source.filename
                rt_bytes, rt_sha = _download_staged(
                    client,
                    spec.source.download_url,
                    rt_path,
                    spec.expected_sha256,
                    emitter=emitter,
                    base_offset=offset,
                    combined_total=combined_total,
                    use_file_total=use_file_total,
                )
                offset += rt_bytes
                runtime_archive_paths.append(rt_path)
                runtime_records.append(
                    {"source_url": spec.source.url, "bytes": rt_bytes, "sha256": rt_sha}
                )
        total_bytes = engine_bytes + sum(rec["bytes"] for rec in runtime_records)
        if runtime_profile is not None:
            emitter.update("extracting", total_bytes, total_bytes)
            win_details = windows_runtime_prepare.prepare(
                SimpleNamespace(
                    out=out,
                    runtime_profile=runtime_profile,
                    archive=archive_path,
                    runtime_archive=runtime_archive_paths[0] if runtime_archive_paths else None,
                )
            )
            emitter.update("preparing", total_bytes, total_bytes)
            win_out = Path(win_details["out"])
            write_managed_engine_receipt(
                win_out,
                family="llama-cpp",
                install_mode=MANAGED_BINARY_INSTALL_MODE,
                version=infer_managed_version(
                    explicit=(profile_info or {}).get("engine_release"),
                    source_url=source.url,
                    fallback_name=win_out.name,
                ),
                source_url=source.url,
            )
            sync_directory(win_out)
            return {
                **win_details,
                "bytes": engine_bytes,
                "sha256": engine_sha256,
                "runtime_receipt": win_details["receipt"],
                "source_record": None,
            }
        planned_libs = (
            scan_runtime_shared_libs(runtime_archive_paths) if runtime_archive_paths else []
        )
        if kind in ("tar_gz", "zip") or planned_libs:
            emitter.update("extracting", total_bytes, total_bytes)
        if kind == "tar_gz":
            output, engine_rel = extract_tar(archive_path, out)
        elif kind == "zip":
            output, engine_rel = extract_zip(archive_path, out)
        else:
            output, engine_rel = install_binary(archive_path, source.filename, out)
        try:
            if planned_libs:
                install_runtime_shared_libs(planned_libs, output, engine_rel)
        except BaseException:
            shutil.rmtree(output.path, ignore_errors=True)
            raise
        engine_path = output.path / engine_rel
        emitter.update("preparing", total_bytes, total_bytes)
    finally:
        shutil.rmtree(staging, ignore_errors=True)
    if os.name != "nt":
        os.chmod(engine_path, 0o755)
    is_ninfer = engine_path.name.lower() in NINFER_BINARIES
    if is_ninfer:
        _finalize_ninfer_bundle(output, engine_path)
    details = {
        "out": str(output.path),
        "engine": str(engine_path),
        "source_record": str(output.path / "engine-prepare.json"),
        "bytes": engine_bytes,
        "sha256": engine_sha256,
        "runtime_receipt": None,
        "ready_to_run": False,
        "model_requests_sent": 0,
    }
    record = {
        "kind": "engine_prepare.v1",
        "schema_version": 3,
        "definition": DEFINITION,
        "parser": PARSER,
        "source_url": source.url,
        "retrieved_at": datetime.now(UTC).isoformat(timespec="seconds").replace("+00:00", "Z"),
        **details,
        **({"family": "ninfer"} if is_ninfer else {}),
        **({"runtime_archives": runtime_records} if runtime_records else {}),
    }
    output.json("engine-prepare.json", record)
    write_managed_engine_receipt(
        output.path,
        family="ninfer" if is_ninfer else "llama-cpp",
        install_mode=MANAGED_BINARY_INSTALL_MODE,
        version=infer_managed_version(
            source_url=source.url,
            fallback_name=output.path.name,
        ),
        source_url=source.url,
    )
    sync_directory(output.path)
    return details


def _finalize_ninfer_bundle(output, engine_path: Path) -> None:
    from inferyard.platforms.local_engines.detect import build_installation

    cuda_dirs = [output.path / "runtime" / "cuda"]
    for child in sorted(output.path.iterdir()):
        if child.is_dir() and not child.is_symlink():
            cuda_dirs.append(child / "runtime" / "cuda")
    for cuda_dir in cuda_dirs:
        if not cuda_dir.is_dir() or cuda_dir.is_symlink():
            continue
        for lib in sorted(cuda_dir.iterdir()):
            if not lib.is_file() or lib.is_symlink():
                continue
            low = lib.name.lower()
            if not (low.endswith(".dll") or ".so" in low):
                continue
            dest = engine_path.parent / lib.name
            if not dest.exists():
                shutil.copy2(lib, dest)
    output.json("installation.json", build_installation("ninfer", engine_path))


def prepare(
    url,
    out,
    *,
    expected_sha256=None,
    runtime_profile=None,
    runtime_url=None,
    runtime_expected_sha256=None,
    runtime_sources=None,
    timeout_seconds=1800,
    client=None,
    progress_stream=False,
    resume=False,
    proxy_origin=None,
):
    source = parse_engine_source(url)
    expected_sha256 = validate_sha256(expected_sha256)
    runtime_specs = normalize_runtime_specs(
        source.url,
        runtime_profile=runtime_profile,
        runtime_url=runtime_url,
        runtime_expected_sha256=runtime_expected_sha256,
        runtime_sources=runtime_sources,
    )
    _timeout(timeout_seconds)
    try:
        if resume:
            candidate = Path(out).absolute()
            parent = candidate.parent.resolve(strict=True)
            if not parent.is_dir():
                raise NotADirectoryError(parent)
            out = parent / candidate.name
        else:
            out = new_path(out)
    except OSError as exc:
        raise PreparationError(
            "io_error",
            4,
            details=failure_details("prepare", classify_os_error(exc)),
        ) from None
    kind = None
    profile_info = None
    if runtime_profile is not None:
        profile_info = _validate_runtime_profile(
            runtime_profile, runtime_specs, expected_sha256
        )
    else:
        kind = _archive_kind(source.filename)
    emitter = ProgressEmitter(enabled=progress_stream)
    return run_with_client(
        timeout_seconds,
        client,
        lambda active: _prepare_loaded(
            source,
            out,
            kind=kind,
            expected_sha256=expected_sha256,
            runtime_profile=runtime_profile,
            runtime_specs=runtime_specs,
            profile_info=profile_info,
            client=active,
            emitter=emitter,
            resume=resume,
        ),
        proxy_origin=proxy_origin,
    )
