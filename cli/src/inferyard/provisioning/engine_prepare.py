"""Download, verify, and unpack one engine archive, standalone binary, or pinned Windows runtime."""

import os
import shutil
import tempfile
import zipfile
from contextlib import ExitStack, suppress
from pathlib import Path, PurePosixPath
from types import SimpleNamespace

from inferyard.provisioning import runtime_profiles
from inferyard.provisioning.engine_source import (
    DEFINITION, PARSER, _timeout, download_to_stream, parse_engine_source, run_with_client,
    validate_sha256,
)
from inferyard.provisioning.linux_cuda_runtime import (
    RuntimeArchiveSpec, install_runtime_shared_libs, known_archive_bytes, normalize_runtime_specs,
    runtime_part_names, scan_runtime_shared_libs,
)
from inferyard.provisioning.managed_engine_receipt import (
    MANAGED_BINARY_INSTALL_MODE, MANAGED_ENGINE_RECEIPT_NAME, infer_managed_version,
    write_managed_engine_receipt,
)
from inferyard.provisioning.preparation_io import (
    NewDirectory, PreparationError, base_details, failure_details, file_record, new_path,
    require_platform, resolve_output_path, utc_now_iso,
)
from inferyard.provisioning.runtime_archive import (
    ENGINE_BINARIES, NINFER_BINARIES, extract_tar, extract_zip, install_binary,
    publish_staged_directory, zip_entries,
)
from inferyard.provisioning.runtime_verification import query_version, verify_files
from inferyard.provisioning.transfer_progress import (
    ProgressEmitter, download_resumable_part, open_output_directory,
)


def prepare_windows_runtime(request, *, _on_staged=None):
    """Prepare caller-supplied pinned Windows archives; never download or start a service."""
    require_platform(("Windows", "x64"))
    final_out = new_path(request.out, (request.archive, request.runtime_archive))
    profile, digest = runtime_profiles.load_profile(request.runtime_profile)
    if profile["mode"] == "cuda" and request.runtime_archive is None:
        raise PreparationError("runtime_archive_required")
    if profile["mode"] == "cpu" and request.runtime_archive is not None:
        raise PreparationError("runtime_archive_forbidden")
    sources = {"engine": request.archive, "runtime": request.runtime_archive}
    stage_root = Path(tempfile.mkdtemp(prefix=".engine-prepare-", dir=final_out.parent))
    try:
        with ExitStack() as stack:
            packages = {}
            for archive in profile["archives"]:
                source = sources[archive["role"]]
                record = file_record(source)
                if (record["bytes"], record["sha256"]) != (archive["bytes"], archive["sha256"]):
                    raise PreparationError("archive_identity_mismatch")
                try:
                    package = stack.enter_context(zipfile.ZipFile(source))
                    entries = zip_entries(package)
                except zipfile.BadZipFile:
                    raise PreparationError("unsafe_archive_entry") from None
                expected = {m["path"]: m for m in profile["members"] if m["role"] == archive["role"]}
                if set(entries) != set(expected) or any(entries[n].file_size != m["bytes"] for n, m in expected.items()):
                    raise PreparationError("runtime_asset_mismatch")
                packages[archive["role"]] = package
            output = NewDirectory(stage_root / final_out.name, tuple(sources.values()))
            _, manifest, libraries, final_files = runtime_profiles.output_files(profile["members"])
            for relative, member in sorted(final_files.items()):
                with packages[member["role"]].open(member["path"]) as stream:
                    output.copy(relative, stream, member)
        verify_files(output.path, profile)
        output.json(manifest, libraries)
        staged_engine = output.path / profile["engine_binary"]
        version = query_version(staged_engine, profile["version_pattern"], timeout=profile["version_timeout_seconds"])
        verify_files(output.path, profile, metadata=True)
        receipt = {
            "kind": "community_runtime_receipt.v1", "schema_version": 3, "profile_sha256": digest,
            "engine_sha256": libraries[PurePosixPath(profile["engine_binary"]).name],
            "version": version, "model_requests_sent": 0, "ready_to_run": False,
            **{k: profile[k] for k in (
                "profile", "platform", "architecture", "mode", "engine_release",
                "archives", "engine_binary", "runtime_library_manifest", "libraries",
            )},
        }
        output.json("runtime-receipt.json", receipt)
        if _on_staged is not None:
            _on_staged(output.path, final_out)
        publish_staged_directory(output.path, final_out)
    finally:
        shutil.rmtree(stage_root, ignore_errors=True)
    return {
        **base_details(final_out), "profile": profile["profile"], "mode": profile["mode"],
        "engine": str(final_out / profile["engine_binary"]), "engine_sha256": receipt["engine_sha256"],
        "runtime_library_manifest": str(final_out / manifest),
        "receipt": str(final_out / "runtime-receipt.json"),
    }


def _archive_kind(filename):
    lower = filename.lower()
    if lower.endswith((".tar.gz", ".tgz")):
        return "tar_gz"
    if lower.endswith(".zip"):
        return "zip"
    if filename in ENGINE_BINARIES:
        return "binary"
    raise PreparationError("engine_binary_missing")


def _validate_runtime_profile(runtime_profile, runtime_specs: list[RuntimeArchiveSpec], expected_sha256):
    require_platform(("Windows", "x64"))
    profile, _ = runtime_profiles.load_profile(runtime_profile)
    if profile["mode"] == "cuda" and not runtime_specs:
        raise PreparationError("runtime_archive_required")
    if profile["mode"] == "cpu" and runtime_specs:
        raise PreparationError("runtime_archive_forbidden")
    by_role = {archive["role"]: archive for archive in profile["archives"]}
    checks = [(expected_sha256, by_role["engine"]["sha256"])]
    if runtime_specs and "runtime" in by_role:
        checks.append((runtime_specs[0].expected_sha256, by_role["runtime"]["sha256"]))
    for provided, required in checks:
        if provided is not None and provided != required:
            raise PreparationError("engine_checksum_mismatch", details=failure_details("verify", "engine_checksum_mismatch"))
    return profile


def _resolve_combined_total(engine_known: int | None, runtime_specs: list[RuntimeArchiveSpec]) -> int | None:
    if not runtime_specs or engine_known is None or engine_known <= 0:
        return None
    rt_known = [spec.known_bytes for spec in runtime_specs]
    return engine_known + sum(b for b in rt_known if b is not None) if all(isinstance(b, int) and b > 0 for b in rt_known) else None


def _download_staged(client, url, path, expected_sha256, *, emitter=None, base_offset=0, combined_total=None, use_file_total=True):
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("wb") as stream:
        size, digest = download_to_stream(
            client, url, stream, expected_sha256=expected_sha256, emitter=emitter,
            base_offset=base_offset, combined_total=combined_total, use_file_total=use_file_total,
        )
        stream.flush()
        os.fsync(stream.fileno())
    return size, digest


def _stage_archives(
    source, out, *, expected_sha256, runtime_specs: list[RuntimeArchiveSpec],
    client, emitter, combined_total, resume: bool,
):
    use_file_total, part_name = not bool(runtime_specs), source.filename + ".part"
    rt_part_names = runtime_part_names(part_name, runtime_specs)
    output = (
        open_output_directory(
            out, resume=True, allowed_parts={part_name, *rt_part_names},
            final_names={
                "engine-prepare.json", "runtime-receipt.json", "installation.json",
                MANAGED_ENGINE_RECEIPT_NAME, source.filename, *ENGINE_BINARIES,
            },
        )
        if resume else None
    )
    staging = None if resume else Path(tempfile.mkdtemp(prefix=".engine-prepare-", dir=out.parent))

    def _fetch(url, rel_dest, part, expected_size, expected_sha, base_offset):
        if output is not None:
            return download_resumable_part(
                client, url, output, part, incomplete_reason="engine_acquire_incomplete",
                resume=True, expected_size=expected_size, expected_sha256=expected_sha,
                emitter=emitter, base_offset=base_offset, combined_total=combined_total, use_file_total=use_file_total,
            )
        assert staging is not None
        return _download_staged(
            client, url, staging / rel_dest, expected_sha, emitter=emitter,
            base_offset=base_offset, combined_total=combined_total, use_file_total=use_file_total,
        )

    runtime_records: list[dict] = []
    try:
        engine_bytes, engine_sha256 = _fetch(source.download_url, Path("engine") / source.filename, part_name, None, expected_sha256, 0)
        combined_total = combined_total or _resolve_combined_total(engine_bytes, runtime_specs)
        offset = engine_bytes
        for idx, (spec, rt_part) in enumerate(zip(runtime_specs, rt_part_names, strict=True)):
            rt_bytes, rt_sha = _fetch(
                spec.source.download_url, Path(f"runtime_{idx:02d}") / spec.source.filename,
                rt_part, spec.known_bytes, spec.expected_sha256, offset,
            )
            offset += rt_bytes
            runtime_records.append({"source_url": spec.source.url, "bytes": rt_bytes, "sha256": rt_sha})
    except PreparationError as exc:
        if output is not None and exc.reason == "engine_checksum_mismatch":
            with suppress(OSError):
                os.rmdir(output.path)
        if staging is not None:
            shutil.rmtree(staging, ignore_errors=True)
        raise
    except BaseException:
        if staging is not None:
            shutil.rmtree(staging, ignore_errors=True)
        raise

    if output is not None:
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
    else:
        assert staging is not None
        archive_path = staging / "engine" / source.filename
        runtime_archive_paths = [staging / f"runtime_{idx:02d}" / spec.source.filename for idx, spec in enumerate(runtime_specs)]
    return staging, archive_path, runtime_archive_paths, runtime_records, engine_bytes, engine_sha256


def _prepare_loaded(
    source, out, *, kind, expected_sha256, runtime_profile,
    runtime_specs: list[RuntimeArchiveSpec], profile_info, client, emitter, resume,
):
    combined_total, effective_sha256, effective_specs = None, expected_sha256, list(runtime_specs)
    if profile_info is not None:
        by_role = {archive["role"]: archive for archive in profile_info["archives"]}
        combined_total = sum(archive["bytes"] for archive in profile_info["archives"])
        effective_sha256 = effective_sha256 or by_role["engine"]["sha256"]
        if effective_specs and effective_specs[0].expected_sha256 is None and "runtime" in by_role:
            effective_specs[0] = RuntimeArchiveSpec(
                source=effective_specs[0].source, expected_sha256=by_role["runtime"]["sha256"], known_bytes=by_role["runtime"]["bytes"],
            )
    if combined_total is None and effective_specs:
        combined_total = _resolve_combined_total(known_archive_bytes(source.url), effective_specs)

    staging, archive_path, runtime_archive_paths, runtime_records, engine_bytes, engine_sha256 = _stage_archives(
        source, out, expected_sha256=effective_sha256 if resume else expected_sha256,
        runtime_specs=effective_specs, client=client, emitter=emitter, combined_total=combined_total, resume=resume,
    )
    try:
        total_bytes = engine_bytes + sum(rec["bytes"] for rec in runtime_records)
        if runtime_profile is not None:
            emitter.update("extracting", total_bytes, total_bytes)

            def _write_win_receipt(staged_out: Path, final_out: Path) -> None:
                emitter.update("preparing", total_bytes, total_bytes)
                write_managed_engine_receipt(
                    staged_out, family="llama-cpp", install_mode=MANAGED_BINARY_INSTALL_MODE,
                    version=infer_managed_version(explicit=(profile_info or {}).get("engine_release"), source_url=source.url, fallback_name=final_out.name),
                    source_url=source.url,
                )

            win_details = prepare_windows_runtime(
                SimpleNamespace(
                    out=out, runtime_profile=runtime_profile, archive=archive_path,
                    runtime_archive=runtime_archive_paths[0] if runtime_archive_paths else None,
                ),
                _on_staged=_write_win_receipt,
            )
            return {**win_details, "bytes": engine_bytes, "sha256": engine_sha256, "runtime_receipt": win_details["receipt"], "source_record": None}
        planned_libs = scan_runtime_shared_libs(runtime_archive_paths) if runtime_archive_paths else []
        if kind in ("tar_gz", "zip") or planned_libs:
            emitter.update("extracting", total_bytes, total_bytes)
        staged_out = staging / "output"
        output, engine_rel = (
            extract_tar(archive_path, staged_out) if kind == "tar_gz"
            else extract_zip(archive_path, staged_out) if kind == "zip"
            else install_binary(archive_path, source.filename, staged_out)
        )
        if planned_libs:
            install_runtime_shared_libs(planned_libs, output, engine_rel)
        staged_engine = output.path / engine_rel
        emitter.update("preparing", total_bytes, total_bytes)
        if os.name != "nt":
            os.chmod(staged_engine, 0o755)
        is_ninfer = staged_engine.name.lower() in NINFER_BINARIES
        if is_ninfer:
            _finalize_ninfer_bundle(output, staged_engine, final_out=out)
        final_engine = out / engine_rel
        details = {
            "out": str(out), "engine": str(final_engine), "source_record": str(out / "engine-prepare.json"),
            "bytes": engine_bytes, "sha256": engine_sha256, "runtime_receipt": None, "ready_to_run": False, "model_requests_sent": 0,
        }
        output.json("engine-prepare.json", {
            "kind": "engine_prepare.v1", "schema_version": 3, "definition": DEFINITION, "parser": PARSER,
            "source_url": source.url, "retrieved_at": utc_now_iso(), **details,
            **({"family": "ninfer"} if is_ninfer else {}),
            **({"runtime_archives": runtime_records} if runtime_records else {}),
        })
        write_managed_engine_receipt(
            output.path, family="ninfer" if is_ninfer else "llama-cpp", install_mode=MANAGED_BINARY_INSTALL_MODE,
            version=infer_managed_version(source_url=source.url, fallback_name=out.name), source_url=source.url,
        )
        publish_staged_directory(output.path, out)
        return details
    finally:
        shutil.rmtree(staging, ignore_errors=True)


def _remap_staged_path(raw: str, staged_root: Path, final_out: Path) -> str:
    candidate = Path(raw)
    if candidate.is_relative_to(staged_root):
        return str(final_out / candidate.relative_to(staged_root))
    return raw


def _finalize_ninfer_bundle(output, engine_path: Path, *, final_out: Path | None = None) -> None:
    from inferyard.platforms.local_engines.detect import build_installation

    cuda_dirs = [output.path / "runtime" / "cuda"] + [
        child / "runtime" / "cuda" for child in sorted(output.path.iterdir())
        if child.is_dir() and not child.is_symlink()
    ]
    for cuda_dir in cuda_dirs:
        if not cuda_dir.is_dir() or cuda_dir.is_symlink():
            continue
        for lib in sorted(cuda_dir.iterdir()):
            low = lib.name.lower()
            if lib.is_file() and not lib.is_symlink() and (low.endswith(".dll") or ".so" in low):
                if not (dest := engine_path.parent / lib.name).exists():
                    shutil.copy2(lib, dest)
    installation = build_installation("ninfer", engine_path)
    if final_out is not None:
        staged_root = output.path.resolve(strict=True)
        installation["executable"] = _remap_staged_path(installation["executable"], staged_root, final_out)
        installation["working_directory"] = _remap_staged_path(installation["working_directory"], staged_root, final_out)
        installation["runtime_roots"] = [
            _remap_staged_path(item, staged_root, final_out) for item in installation["runtime_roots"]
        ]
    output.json("installation.json", installation)


def prepare(
    url, out, *, expected_sha256=None, runtime_profile=None, runtime_url=None,
    runtime_expected_sha256=None, runtime_sources=None, timeout_seconds=1800,
    client=None, progress_stream=False, resume=False, proxy_origin=None,
):
    source, expected_sha256 = parse_engine_source(url), validate_sha256(expected_sha256)
    runtime_specs = normalize_runtime_specs(
        source.url, runtime_profile=runtime_profile, runtime_url=runtime_url,
        runtime_expected_sha256=runtime_expected_sha256, runtime_sources=runtime_sources,
    )
    _timeout(timeout_seconds)
    out = resolve_output_path(out, resume=resume, stage="prepare")
    profile_info, kind = (
        (_validate_runtime_profile(runtime_profile, runtime_specs, expected_sha256), None)
        if runtime_profile is not None else (None, _archive_kind(source.filename))
    )
    emitter = ProgressEmitter(enabled=progress_stream)
    return run_with_client(
        timeout_seconds, client,
        lambda active: _prepare_loaded(
            source, out, kind=kind, expected_sha256=expected_sha256, runtime_profile=runtime_profile,
            runtime_specs=runtime_specs, profile_info=profile_info, client=active, emitter=emitter, resume=resume,
        ),
        proxy_origin=proxy_origin,
    )
