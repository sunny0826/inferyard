"""Resolve HuggingFace and ModelScope GGUF URLs to pinned commit revisions."""

from __future__ import annotations

from dataclasses import dataclass
from urllib.parse import parse_qsl, quote, urlsplit

import httpx

from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError
from inferyard.provisioning.acquire_errors import classify_http_status, failure_details
from inferyard.provisioning.http_client import (
    build_http_timeout,
    origin_of,
    run_with_http_client,
    validate_proxy_origin,
)
from inferyard.provisioning.model_source import (
    OWNER_REPO,
    PLATFORMS,
    REVISION,
    build_tree_api_url,
    decode_validated_path_parts,
    extract_modelscope_files,
    extract_tree_item_size,
    parse_directory_source,
    parse_source,
    read_token_env,
)
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.transfer_progress import parse_content_length

_RESOLVE_FAILED = "model_resolve_failed"


def _resolve_err(stage: str, cause: str) -> PreparationError:
    return PreparationError(_RESOLVE_FAILED, details=failure_details(stage, cause))


@dataclass(frozen=True, slots=True)
class ResolvableModelSource:
    platform: str
    repository: str
    ref: str
    path: str
    kind: str = "gguf"

    @property
    def host(self) -> str:
        return "huggingface.co" if self.platform == "huggingface" else "modelscope.cn"


def _timeout(seconds: int | float) -> httpx.Timeout:
    return build_http_timeout(seconds, error_reason="invalid_model_source")


def _extract_segments(host: str, decoded: list[str]) -> tuple[str, str, str, list[str]]:
    if (
        host == "modelscope.cn"
        and len(decoded) >= 6
        and decoded[0] == "models"
        and (decoded[3] in ("blob", "resolve") or (len(decoded) >= 7 and decoded[3:5] == ["file", "view"]))
    ):
        idx = 5 if decoded[3] == "file" else 4
        return decoded[1], decoded[2], decoded[idx], decoded[idx + 1 :]
    if len(decoded) < 5 or decoded[2] not in ("blob", "resolve"):
        raise ValueError
    return decoded[0], decoded[1], decoded[3], decoded[4:]


def _extract_directory_segments(host: str, decoded: list[str]) -> tuple[str, str, str, list[str]]:
    if host == "modelscope.cn" and len(decoded) >= 3 and decoded[0] == "models":
        owner, repo, tail = decoded[1], decoded[2], decoded[3:]
        if not tail or (len(tail) == 1 and tail[0] in ("files", "summary")):
            return owner, repo, "master", []
        if len(tail) >= 2 and tail[0] == "tree":
            return owner, repo, tail[1], tail[2:]
        if len(tail) >= 3 and tail[0] in ("blob", "resolve"):
            return owner, repo, tail[1], tail[2:-1]
        raise ValueError
    owner, repo, tail = decoded[0], decoded[1], decoded[2:]
    if not tail:
        return owner, repo, "main" if host == "huggingface.co" else "master", []
    if len(tail) >= 2 and tail[0] == "tree":
        return owner, repo, tail[1], tail[2:]
    if len(tail) >= 3 and tail[0] in ("blob", "resolve"):
        return owner, repo, tail[1], tail[2:-1]
    raise ValueError


def parse_resolvable_source(raw_url: str, *, kind: str = "auto") -> ResolvableModelSource:
    """Parse one HuggingFace or ModelScope GGUF, NInfer, or directory URL."""
    if kind not in ("auto", "gguf", "ninfer", "directory"):
        raise PreparationError("invalid_model_source")
    try:
        if (
            not isinstance(raw_url, str)
            or not raw_url.isascii()
            or any(ord(c) < 33 or ord(c) == 127 for c in raw_url)
            or "#" in raw_url
        ):
            raise ValueError
        parsed = urlsplit(raw_url)
        host = parsed.netloc.lower()
        if (
            parsed.scheme != "https"
            or parsed.username is not None
            or parsed.password is not None
            or "@" in parsed.netloc
            or host not in PLATFORMS
        ):
            raise ValueError
        if "?" in raw_url and parse_qsl(parsed.query, keep_blank_values=True) not in (
            [("download", "true")],
            [("download", "1")],
        ):
            raise ValueError
        decoded = decode_validated_path_parts(parsed.path.split("/"), min_len=3)
        want_directory = kind == "directory" or (
            kind == "auto"
            and not decoded[-1].lower().endswith((".gguf", ".ninfer"))
            and ("tree" in decoded[2:4] or len(decoded) == 2)
        )
        if want_directory:
            owner, repo, ref, sub_parts = _extract_directory_segments(host, decoded)
            target_kind = "directory"
        else:
            owner, repo, ref, sub_parts = _extract_segments(host, decoded)
            target_kind = "ninfer" if kind == "ninfer" or (kind == "auto" and decoded[-1].endswith(".ninfer")) else "gguf"
        if not OWNER_REPO.fullmatch(owner) or not OWNER_REPO.fullmatch(repo):
            raise ValueError
        if not ref or ".." in ref or any(ord(c) < 33 or ord(c) == 127 or c in "/\\:" for c in ref):
            raise ValueError
        rel_path = "/".join(sub_parts)
        if target_kind in ("gguf", "ninfer"):
            ext = f".{target_kind}"
            if not sub_parts or not rel_path.endswith(ext) or len(sub_parts[-1]) <= len(ext):
                raise ValueError
        return ResolvableModelSource(PLATFORMS[host], f"{owner}/{repo}", ref, rel_path, target_kind)
    except ValueError, UnicodeError:
        raise PreparationError("invalid_model_source") from None


def _parse_json_object(response: httpx.Response, *, stage: str) -> dict:
    try:
        payload = strict_json_loads(response.text)
    except ContractError, ValueError:
        raise _resolve_err(stage, "upstream_http_error") from None
    if not isinstance(payload, dict):
        raise _resolve_err(stage, "upstream_http_error")
    return payload


def _resolve_huggingface_revision(
    client: httpx.Client, parsed: ResolvableModelSource, headers: dict[str, str]
) -> str:
    url = f"https://huggingface.co/api/models/{parsed.repository}/revision/{quote(parsed.ref, safe='')}"
    resp = client.get(url, headers=headers)
    if resp.status_code != 200:
        raise _resolve_err("resolve", classify_http_status(resp.status_code))
    sha = _parse_json_object(resp, stage="resolve").get("sha")
    if not isinstance(sha, str) or REVISION.fullmatch(sha) is None:
        raise _resolve_err("resolve", "upstream_http_error")
    return sha.lower()


def _extract_modelscope_sha(data: dict, file_path: str, *, directory: bool = False) -> str:
    if data.get("Success") is False or (isinstance(data.get("Code"), int) and data.get("Code") != 200):
        raise _resolve_err("resolve", "not_found" if data.get("Code") == 404 else "upstream_http_error")
    payload = data.get("Data") if isinstance(data.get("Data"), dict) else data
    if (files := extract_modelscope_files(data)) is not None:
        prefix = f"{file_path}/" if directory and file_path else ""
        for item in files:
            if not isinstance(item, dict):
                continue
            item_path = item.get("Path")
            matched = (
                (not prefix or (isinstance(item_path, str) and item_path.startswith(prefix)))
                if directory
                else (item_path == file_path)
            )
            if not matched:
                continue
            if isinstance(rev := item.get("Revision"), str) and REVISION.fullmatch(rev):
                return rev.lower()
            if not directory:
                break
        else:
            if not directory or prefix:
                raise _resolve_err("resolve", "not_found")
    committer = payload.get("LatestCommitter")
    for candidate in (payload.get("Revision"), payload.get("sha"), committer.get("Id") if isinstance(committer, dict) else None):
        if isinstance(candidate, str) and REVISION.fullmatch(candidate):
            return candidate.lower()
    raise _resolve_err("resolve", "upstream_http_error")


def _resolve_modelscope_revision(
    client: httpx.Client, parsed: ResolvableModelSource, headers: dict[str, str]
) -> str:
    resp = client.get(build_tree_api_url("modelscope", parsed.repository, parsed.ref), headers=headers)
    if resp.status_code != 200:
        raise _resolve_err("resolve", classify_http_status(resp.status_code))
    return _extract_modelscope_sha(
        _parse_json_object(resp, stage="resolve"), parsed.path, directory=(parsed.kind == "directory")
    )


def _probe_directory_bytes(
    client: httpx.Client, parsed: ResolvableModelSource, revision: str, headers: dict[str, str]
) -> int | None:
    resp = client.get(build_tree_api_url(parsed.platform, parsed.repository, revision, parsed.path), headers=headers)
    if resp.status_code in (401, 403, 404, 429):
        raise _resolve_err("probe", classify_http_status(resp.status_code))
    if resp.status_code != 200:
        return None
    try:
        payload = strict_json_loads(resp.text)
    except ContractError, ValueError:
        return None
    if parsed.platform == "huggingface" and isinstance(payload, list):
        items = [i for i in payload if isinstance(i, dict) and i.get("type") == "file"]
    elif parsed.platform == "modelscope" and isinstance(payload, dict) and (files := extract_modelscope_files(payload)) is not None:
        prefix = f"{parsed.path}/" if parsed.path else ""
        items = [
            i for i in files
            if isinstance(i, dict) and (not prefix or (isinstance(i.get("Path"), str) and i["Path"].startswith(prefix)))
        ]
    else:
        return None
    total = sum(sz for item in items if (sz := extract_tree_item_size(item, parsed.platform)) is not None)
    return total if total > 0 else None


def _probe_download_bytes(client: httpx.Client, download_url: str, headers: dict[str, str]) -> int | None:
    resp = client.head(download_url, headers=headers)
    if resp.status_code in (405, 501):
        return None
    if resp.status_code >= 400:
        raise _resolve_err("probe", classify_http_status(resp.status_code))
    return parse_content_length(resp.headers)


def _resolve_with_client(client: httpx.Client, parsed: ResolvableModelSource, token: str | None) -> dict:
    already_pinned = bool(REVISION.fullmatch(parsed.ref))
    auth = {"Authorization": f"Bearer {token}"} if token is not None else {}
    api_headers = {"Accept": "application/json", **auth}
    head_headers = {"Accept-Encoding": "identity", **auth}

    if already_pinned:
        revision = parsed.ref.lower()
    elif parsed.platform == "huggingface":
        revision = _resolve_huggingface_revision(client, parsed, api_headers)
    else:
        revision = _resolve_modelscope_revision(client, parsed, api_headers)

    if parsed.kind == "directory":
        suffix = f"/{quote(parsed.path, safe='/')}" if parsed.path else ""
        src = parse_directory_source(f"https://{parsed.host}/{parsed.repository}/tree/{revision}{suffix}")
        return {
            "definition": "model-resolve.v1",
            "kind": "directory",
            "platform": src.platform,
            "repository": src.repository,
            "revision": src.revision,
            "path": src.subpath,
            "pinned_url": src.pinned_url,
            "download_url": src.pinned_url,
            "filename": (src.subpath or src.repository).rsplit("/", 1)[-1],
            "bytes": _probe_directory_bytes(client, parsed, revision, api_headers),
            "already_pinned": already_pinned,
            "model_requests_sent": 0,
        }

    pinned_url = f"https://{parsed.host}/{parsed.repository}/blob/{revision}/{quote(parsed.path, safe='/')}"
    src = parse_source(pinned_url)
    return {
        "definition": "model-resolve.v1",
        "platform": src.platform,
        "repository": src.repository,
        "revision": src.revision,
        "path": src.path,
        "pinned_url": pinned_url,
        "download_url": src.download_url,
        "filename": src.path.rsplit("/", 1)[-1],
        "bytes": _probe_download_bytes(client, src.download_url, head_headers),
        "already_pinned": already_pinned,
        "model_requests_sent": 0,
    }


def resolve_model_url(
    url: str, *, kind: str = "auto", token_env: str | None = None,
    timeout_seconds: int | float = 30, proxy_origin: str | None = None,
    client: httpx.Client | None = None,
) -> dict:
    """Resolve one HF/ModelScope GGUF or directory URL to a pinned commit revision."""
    parsed = parse_resolvable_source(url, kind=kind)
    validate_proxy_origin(proxy_origin)
    _timeout(timeout_seconds)
    token = read_token_env(token_env, missing_reason=_RESOLVE_FAILED)
    return run_with_http_client(
        timeout_seconds, client, lambda active: _resolve_with_client(active, parsed, token),
        proxy_origin=proxy_origin,
        auth_origin=origin_of(f"https://{parsed.host}") if token is not None else None,
        timeout_factory=_timeout, http_error_reason=_RESOLVE_FAILED,
        http_error_stage="resolve", handle_os_error=False,
    )
