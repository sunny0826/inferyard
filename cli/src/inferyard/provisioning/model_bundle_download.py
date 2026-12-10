"""Multi-shard GGUF and directory-model (MLX/safetensors) acquisition helpers."""

from __future__ import annotations

import os
from pathlib import Path, PurePosixPath

import httpx

from inferyard.contracts.json_digest import JSONRecord, JSONValue, digest as canonical_digest
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError
from inferyard.platforms.model_assets import DEFINITION as MODEL_ASSETS_DEFINITION, is_asset
from inferyard.platforms.output_tree import anchored
from inferyard.platforms.platform_io import sync_directory
from inferyard.provisioning.preparation_io import (
    classify_http_status, classify_httpx_error, failure_details, PreparationError,
    StreamOpenError, new_path, utc_now_iso,
)
from inferyard.provisioning.http_client import origin_of, run_with_http_client, validate_proxy_origin
from inferyard.provisioning.model_source import (
    DEFINITION_V3, PARSER, SHA256, ModelDirectorySource, ModelSource, build_file_download_url,
    build_tree_api_url, extract_modelscope_files, extract_tree_item_size, parse_directory_source,
    parse_gguf_shard_filename,
)
from inferyard.provisioning.transfer_progress import (
    ProgressEmitter, ResumeDirectory, cleanup_parts, download_resumable_part, open_output_directory,
    parse_content_length,
)

INCOMPLETE = "model_acquire_incomplete"


def _safe_relpath(raw_path: str, prefix: str = "") -> str | None:
    if not isinstance(raw_path, str) or not raw_path or "\x00" in raw_path or "\\" in raw_path:
        return None
    if raw_path.startswith("/") or raw_path.endswith("/"):
        return None
    parts = raw_path.split("/")
    if any(part in ("", ".", "..") or ":" in part or part.startswith(".") for part in parts):
        return None
    if prefix:
        prefix_parts = prefix.split("/")
        if len(parts) <= len(prefix_parts) or parts[: len(prefix_parts)] != prefix_parts:
            return None
        parts = parts[len(prefix_parts) :]
    return None if any(part.startswith(".") for part in parts) else "/".join(parts)


def _part_name_for_relpath(rel_path: str, index: int, used: set[str]) -> str:
    candidate = f"{rel_path}.part"
    part = candidate if ("/" not in rel_path and candidate not in used) else f"part_{index:04d}_{Path(rel_path).name}.part"
    used.add(part)
    return part


def _probe_optional_size(client: httpx.Client, url: str, headers: dict[str, str]) -> int | None:
    try:
        resp = client.head(url, headers=headers)
        if resp.status_code in (200, 206):
            return parse_content_length(resp.headers)
    except httpx.HTTPError:
        pass
    return None


def _ensure_parent_dirs(output, rel_dir: PurePosixPath) -> None:
    if rel_dir == PurePosixPath("."):
        return
    if isinstance(output, ResumeDirectory):
        ctx = output.check_context() if hasattr(output, "check_context") else anchored(output.path, output.identity)
        with ctx as (tree, handle):
            for part in rel_dir.parts:
                handle = tree.descend(handle, part, create=True)
        return
    output.directory(Path(*rel_dir.parts))


def _download_staged_files(
    client: httpx.Client, output: ResumeDirectory, items: list[tuple[str, str, str, int | None, str | None]],
    token: str | None, *, emitter: ProgressEmitter, resume: bool,
) -> tuple[list[JSONRecord], int]:
    headers = {"Accept-Encoding": "identity", **({"Authorization": f"Bearer {token}"} if token is not None else {})}
    known_sizes = [item[3] for item in items if isinstance(item[3], int) and item[3] > 0]
    combined_total = sum(known_sizes) if known_sizes and len(known_sizes) == len(items) else None
    offset, downloaded = 0, []
    for rel_path, url, part_name, expected_size, expected_sha256 in items:
        try:
            size, digest = download_resumable_part(
                client, url, output, part_name, incomplete_reason=INCOMPLETE, headers=headers,
                resume=resume, expected_size=expected_size, expected_sha256=expected_sha256,
                require_nonempty=True, checksum_mismatch_reason="checksum_mismatch",
                emitter=emitter, base_offset=offset, combined_total=combined_total,
                use_file_total=len(items) == 1,
            )
        except StreamOpenError as exc:
            raise PreparationError(INCOMPLETE, details=failure_details("download_open", exc.cause)) from None
        offset += size
        downloaded.append((rel_path, part_name, size, digest))

    emitter.update("preparing", offset, combined_total or offset)
    entries: list[JSONRecord] = []
    for rel_path, part_name, size, digest in downloaded:
        rel_posix = PurePosixPath(rel_path)
        _ensure_parent_dirs(output, rel_posix.parent)
        os.rename(output.path / part_name, output.path.joinpath(*rel_posix.parts))
        entries.append({"path": rel_path, "sha256": digest, "size": size})
    sync_directory(output.path)
    entries.sort(key=lambda item: str(item["path"]))
    return entries, offset


def _finalize_bundle(
    active: httpx.Client, output, staged_items: list[tuple[str, str, str, int | None, str | None]],
    *, allowed_parts: set[str], token: str | None, emitter: ProgressEmitter,
    resume: bool, record_fields: dict, include_shards_in_record: bool = False,
) -> tuple[list[dict], int, str]:
    try:
        entries, total_bytes = _download_staged_files(
            active, output, staged_items, token, emitter=emitter, resume=resume
        )
        manifest_sha = canonical_digest(entries)
        manifest = {
            "definition": MODEL_ASSETS_DEFINITION,
            "path": str(output.path),
            "sha256": manifest_sha,
            "files": entries,
        }
        output.json("model-assets.json.part", manifest)
        os.rename(output.path / "model-assets.json.part", output.path / "model-assets.json")
        record = {
            "definition": DEFINITION_V3,
            "parser": PARSER,
            **record_fields,
            **({"shards": entries} if include_shards_in_record else {}),
            "bytes": total_bytes,
            "sha256": manifest_sha,
            "retrieved_at": utc_now_iso(),
        }
        output.json("source.json.part", record)
        os.rename(output.path / "source.json.part", output.path / "source.json")
        sync_directory(output.path)
    except BaseException:
        cleanup_parts(
            output.path,
            {"source.json.part", "model-assets.json.part"} if resume else allowed_parts,
        )
        raise
    return entries, total_bytes, manifest_sha


def _bundle_response(out_path: Path, model_path: Path, kind: str, total_bytes: int, manifest_sha: str, **extra) -> dict:
    return {
        "out": str(out_path),
        "model": str(model_path),
        "kind": kind,
        **extra,
        "source_record": str(out_path / "source.json"),
        "manifest": str(out_path / "model-assets.json"),
        "bytes": total_bytes,
        "sha256": manifest_sha,
        "ready_to_run": False,
        "model_requests_sent": 0,
    }


from collections.abc import Callable
from typing import TypedDict, Unpack


class _BundleOptions(TypedDict):
    timeout_factory: Callable[[int | float], httpx.Timeout]
    timeout_seconds: int | float
    client: httpx.Client | None
    progress_stream: bool
    resume: bool
    proxy_origin: str | None
    runner: Callable[[httpx.Client, Path, ProgressEmitter], JSONRecord]


def _run_bundle(
    host: str, out: str | Path, token: str | None, **opts: Unpack[_BundleOptions]
) -> JSONRecord:
    from inferyard.provisioning.model_source import hf_endpoint_base

    validate_proxy_origin(opts["proxy_origin"])
    resolved_out = Path(out).absolute() if opts["resume"] else new_path(out)
    emitter = ProgressEmitter(enabled=opts["progress_stream"])
    auth_base = hf_endpoint_base() if host == "huggingface.co" else f"https://{host}"
    return run_with_http_client(
        opts["timeout_seconds"], opts["client"], lambda active: opts["runner"](active, resolved_out, emitter),
        proxy_origin=opts["proxy_origin"],
        auth_origin=origin_of(auth_base) if token is not None else None,
        timeout_factory=opts["timeout_factory"], http_error_reason=INCOMPLETE,
    )


def acquire_sharded_gguf(
    source: ModelSource, out, token: str | None, *, timeout_factory, timeout_seconds,
    client=None, progress_stream=False, resume=False, proxy_origin=None,
) -> dict:
    """Download all 1..N shards of a multi-shard GGUF model set atomically."""
    parsed_shard = parse_gguf_shard_filename(source.path.rsplit("/", 1)[-1])
    if parsed_shard is None:
        raise PreparationError("invalid_model_source")
    prefix, _idx, total = parsed_shard
    remote_dir = source.path.rsplit("/", 1)[0] if "/" in source.path else ""
    shard_names = [f"{prefix}-{i:05d}-of-{total:05d}.gguf" for i in range(1, total + 1)]
    used_parts: set[str] = set()
    allowed_parts = {"source.json.part", "model-assets.json.part"}
    final_names = {"source.json", "model-assets.json", *shard_names}
    items_specs: list[tuple[str, str, str]] = []
    for idx, shard_name in enumerate(shard_names):
        part_name = _part_name_for_relpath(shard_name, idx, used_parts)
        allowed_parts.add(part_name)
        remote_path = f"{remote_dir}/{shard_name}" if remote_dir else shard_name
        items_specs.append((shard_name, build_file_download_url(source.platform, source.repository, source.revision, remote_path), part_name))

    def _run(active: httpx.Client, resolved_out: Path, emitter: ProgressEmitter) -> dict:
        output = open_output_directory(resolved_out, resume=resume, allowed_parts=allowed_parts, final_names=final_names)
        head_headers = {"Accept-Encoding": "identity", **({"Authorization": f"Bearer {token}"} if token is not None else {})}
        items = [(rel, url, part, _probe_optional_size(active, url, head_headers), None) for rel, url, part in items_specs]
        first_remote = f"{remote_dir}/{shard_names[0]}" if remote_dir else shard_names[0]
        entries, total_bytes, manifest_sha = _finalize_bundle(
            active, output, items, allowed_parts=allowed_parts, token=token, emitter=emitter,
            resume=resume, include_shards_in_record=True,
            record_fields={
                "kind": "gguf_sharded", "platform": source.platform,
                "repository": source.repository, "revision": source.revision, "path": first_remote,
            },
        )
        return _bundle_response(output.path, output.path / shard_names[0], "gguf", total_bytes, manifest_sha, shards=entries)

    return _run_bundle(
        source.host, out, token, timeout_factory=timeout_factory, timeout_seconds=timeout_seconds,
        client=client, progress_stream=progress_stream, resume=resume, proxy_origin=proxy_origin, runner=_run,
    )


def _extract_entry_sha256(item: dict, platform: str) -> str | None:
    raw = (item.get("lfs") or {}).get("oid") if platform == "huggingface" and isinstance(item.get("lfs"), dict) else item.get("Sha256")
    if isinstance(raw, str) and SHA256.fullmatch(cand := raw.removeprefix("sha256:").strip().lower()):
        return cand
    return None


def _listing_err(cause: str) -> PreparationError:
    return PreparationError(INCOMPLETE, details=failure_details("listing", cause))


def _fetch_directory_tree_payload(
    client: httpx.Client, dir_source: ModelDirectorySource, token: str | None
) -> JSONValue:
    headers = {"Accept": "application/json", **({"Authorization": f"Bearer {token}"} if token is not None else {})}
    try:
        resp = client.get(
            build_tree_api_url(dir_source.platform, dir_source.repository, dir_source.revision, dir_source.subpath),
            headers=headers,
        )
    except httpx.HTTPError as exc:
        raise _listing_err(classify_httpx_error(exc)) from None
    if resp.status_code != 200:
        raise _listing_err(classify_http_status(resp.status_code))
    try:
        return strict_json_loads(resp.text)
    except ContractError, ValueError:
        raise _listing_err("upstream_http_error") from None


def _extract_raw_tree_items(payload: JSONValue, platform: str) -> list[JSONRecord]:
    if platform == "huggingface":
        if not isinstance(payload, list):
            raise _listing_err("upstream_http_error")
        return [i for i in payload if isinstance(i, dict) and i.get("type") == "file"]
    if not isinstance(payload, dict) or payload.get("Success") is False or (files := extract_modelscope_files(payload)) is None:
        raise _listing_err("upstream_http_error")
    return [i for i in files if isinstance(i, dict) and i.get("Type") in (None, "blob", "file")]


def _collect_tree_assets(
    raw_items: list[JSONRecord], dir_source: ModelDirectorySource
) -> list[tuple[str, str, int | None, str | None]]:
    path_key = "path" if dir_source.platform == "huggingface" else "Path"
    selected: list[tuple[str, str, int | None, str | None]] = []
    seen_rel: set[str] = set()
    for item in raw_items:
        repo_path = item.get(path_key)
        if not isinstance(repo_path, str):
            continue
        if "\\" in repo_path or repo_path.startswith("/") or ".." in repo_path.split("/"):
            raise _listing_err("invalid_directory_entry")
        rel_path = _safe_relpath(repo_path, dir_source.subpath)
        if rel_path is None or rel_path in seen_rel or not is_asset(Path(rel_path)):
            continue
        seen_rel.add(rel_path)
        selected.append((
            rel_path,
            build_file_download_url(dir_source.platform, dir_source.repository, dir_source.revision, repo_path),
            extract_tree_item_size(item, dir_source.platform),
            _extract_entry_sha256(item, dir_source.platform),
        ))
    return selected


def _ensure_complete_model_tree(selected: list[tuple[str, str, int | None, str | None]]) -> None:
    rel_names = {rel.lower() for rel, _, _, _ in selected}
    has_config = "config.json" in rel_names
    has_tokenizer = any(
        n in ("tokenizer.json", "tokenizer.model", "tokenizer_config.json") or n.endswith("/tokenizer.json")
        for n in rel_names
    )
    has_weights = any(
        n.endswith(".safetensors") or (Path(n).name.startswith("pytorch_model") and n.endswith(".bin"))
        for n in rel_names
    )
    if not (has_config and has_tokenizer and has_weights):
        raise _listing_err("incomplete_model_directory")


def _list_directory_tree(
    client: httpx.Client, dir_source: ModelDirectorySource, token: str | None
) -> list[tuple[str, str, int | None, str | None]]:
    payload = _fetch_directory_tree_payload(client, dir_source, token)
    raw_items = _extract_raw_tree_items(payload, dir_source.platform)
    selected = _collect_tree_assets(raw_items, dir_source)
    _ensure_complete_model_tree(selected)
    selected.sort(key=lambda item: item[0])
    return selected


def acquire_directory_model(
    url: str, out, token: str | None, *, timeout_factory, timeout_seconds,
    client=None, progress_stream=False, resume=False, proxy_origin=None,
) -> dict:
    """Download a pinned HF/ModelScope directory model (MLX/safetensors) atomically."""
    dir_source = parse_directory_source(url, allow_file_parent=True)

    def _run(active: httpx.Client, resolved_out: Path, emitter: ProgressEmitter) -> dict:
        tree_items = _list_directory_tree(active, dir_source, token)
        used_parts: set[str] = set()
        allowed_parts = {"source.json.part", "model-assets.json.part"}
        final_names = {"source.json", "model-assets.json"}
        staged_items: list[tuple[str, str, str, int | None, str | None]] = []
        for idx, (rel_path, dl_url, size, expected_sha) in enumerate(tree_items):
            part_name = _part_name_for_relpath(rel_path, idx, used_parts)
            allowed_parts.add(part_name)
            final_names.add(rel_path.split("/", 1)[0])
            staged_items.append((rel_path, dl_url, part_name, size, expected_sha))
        output = open_output_directory(resolved_out, resume=resume, allowed_parts=allowed_parts, final_names=final_names)
        entries, total_bytes, manifest_sha = _finalize_bundle(
            active, output, staged_items, allowed_parts=allowed_parts, token=token,
            emitter=emitter, resume=resume,
            record_fields={
                "kind": "directory", "platform": dir_source.platform,
                "repository": dir_source.repository, "revision": dir_source.revision,
                "path": dir_source.subpath,
            },
        )
        return _bundle_response(output.path, output.path, "directory", total_bytes, manifest_sha, files=len(entries))

    return _run_bundle(
        dir_source.host, out, token, timeout_factory=timeout_factory, timeout_seconds=timeout_seconds,
        client=client, progress_stream=progress_stream, resume=resume, proxy_origin=proxy_origin, runner=_run,
    )
