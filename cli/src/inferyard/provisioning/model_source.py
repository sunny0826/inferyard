"""Frozen single-file source URL parsing and source-record validation."""

import math
import os
import re
from dataclasses import dataclass
from datetime import datetime
from urllib.parse import SplitResult, quote, unquote, urlencode, urlsplit

from inferyard.platforms.asset_scan import parse_gguf_shard_filename
from inferyard.provisioning.preparation_io import failure_details, PreparationError, read_json

DEFINITION = "remote_model_source.v1"
DEFINITION_V2 = "remote_model_source.v2"
DEFINITION_V3 = "remote_model_source.v3"
PARSER = "remote-model-source-parser.v1"
REVISION = re.compile(r"[0-9a-fA-F]{40}\Z")
SHA256 = re.compile(r"[0-9a-f]{64}\Z")
OWNER_REPO = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]*\Z")
ENVIRONMENT_NAME = re.compile(r"[A-Za-z_][A-Za-z0-9_]*\Z")
PLATFORMS = {"huggingface.co": "huggingface", "modelscope.cn": "modelscope"}
DEFAULT_HF_ENDPOINT = "https://huggingface.co"
HF_MIRROR_HOST = "hf-mirror.com"
MISMATCH = "model_source_metadata_mismatch"
BUDGET_KEYS = frozenset({"total_seconds", "read_seconds", "cleanup_seconds", "max_bytes"})


def _has_valid_port(parsed: SplitResult) -> bool:
    try:
        _ = parsed.port
    except ValueError:
        return False
    return bool(parsed.hostname)


def _has_invalid_endpoint_parts(parsed: SplitResult) -> bool:
    if parsed.scheme != "https" or not parsed.netloc or "@" in parsed.netloc or not _has_valid_port(parsed):
        return True
    return parsed.username is not None or parsed.password is not None or bool(parsed.query or parsed.fragment)


def _valid_hf_endpoint(raw: str) -> str | None:
    if not raw or not raw.isascii() or any(ord(c) < 33 or ord(c) == 127 for c in raw):
        return None
    parsed = urlsplit(raw)
    if _has_invalid_endpoint_parts(parsed):
        return None
    return f"https://{parsed.netloc.lower()}{parsed.path.rstrip('/')}"


def hf_endpoint_base() -> str:
    """Return validated HTTPS base URL from HF_ENDPOINT, falling back to huggingface.co."""
    return _valid_hf_endpoint(os.environ.get("HF_ENDPOINT", "").strip().rstrip("/")) or DEFAULT_HF_ENDPOINT


def platform_for_host(host: str) -> str | None:
    """Map canonical and mirror hostnames to a supported platform name."""
    lower = host.lower()
    if lower in PLATFORMS:
        return PLATFORMS[lower]
    if lower == HF_MIRROR_HOST:
        return "huggingface"
    endpoint_host = urlsplit(hf_endpoint_base()).netloc.lower()
    if endpoint_host and lower == endpoint_host:
        return "huggingface"
    return None


def build_file_download_url(platform: str, repository: str, revision: str, file_path: str) -> str:
    if platform == "huggingface":
        return f"{hf_endpoint_base()}/{repository}/resolve/{revision}/{quote(file_path, safe='/')}"
    query = urlencode({"Revision": revision, "FilePath": file_path})
    return f"https://modelscope.cn/api/v1/models/{repository}/repo?{query}"


def build_tree_api_url(platform: str, repository: str, revision: str, subpath: str = "") -> str:
    if platform == "huggingface":
        suffix = f"/{quote(subpath, safe='/')}" if subpath else ""
        return f"{hf_endpoint_base()}/api/models/{repository}/tree/{revision}{suffix}?recursive=true"
    query = urlencode({"Revision": revision, "Recursive": "True"})
    return f"https://modelscope.cn/api/v1/models/{repository}/repo/files?{query}"


def extract_tree_item_size(item: dict, platform: str) -> int | None:
    raw = item.get("size") if platform == "huggingface" else item.get("Size")
    if raw is None and platform == "huggingface" and isinstance(item.get("lfs"), dict):
        raw = item["lfs"].get("size")
    return int(raw) if type(raw) is int and raw > 0 else None


def extract_modelscope_files(payload: dict) -> list | None:
    data = payload.get("Data") if isinstance(payload.get("Data"), dict) else payload
    files = data.get("Files")
    return files if isinstance(files, list) else None


@dataclass(frozen=True, slots=True)
class ModelSource:
    platform: str
    repository: str
    revision: str
    path: str

    @property
    def host(self):
        return "huggingface.co" if self.platform == "huggingface" else "modelscope.cn"

    @property
    def download_url(self):
        return build_file_download_url(self.platform, self.repository, self.revision, self.path)


@dataclass(frozen=True, slots=True)
class ModelDirectorySource:
    platform: str
    repository: str
    revision: str
    subpath: str = ""

    @property
    def host(self) -> str:
        return "huggingface.co" if self.platform == "huggingface" else "modelscope.cn"

    @property
    def pinned_url(self) -> str:
        suffix = f"/{quote(self.subpath, safe='/')}" if self.subpath else ""
        return f"https://{self.host}/{self.repository}/tree/{self.revision}{suffix}"


def decode_validated_path_parts(parts: list[str], *, min_len: int = 1) -> list[str]:
    if len(parts) < min_len or parts[0] != "":
        raise ValueError
    if any(re.search(r"%(?![0-9a-fA-F]{2})", part) for part in parts[1:]):
        raise ValueError
    decoded = [unquote(part, errors="strict") for part in parts[1:]]
    for part in decoded:
        if (
            part in ("", ".", "..")
            or not part.isascii()
            or any(ord(c) < 32 or ord(c) == 127 or c in "/\\:" for c in part)
            or part != part.strip()
        ):
            raise ValueError
    return decoded


def _is_clean_url(url: str) -> bool:
    if not isinstance(url, str) or not url.isascii() or "?" in url or "#" in url:
        return False
    return not any(ord(c) < 33 or ord(c) == 127 for c in url)


def _parse_pinned_base(url: str) -> tuple[str, str, str, str, list[str], list[str]]:
    if not _is_clean_url(url):
        raise ValueError
    parsed = urlsplit(url)
    platform = platform_for_host(parsed.netloc.lower())
    if parsed.scheme != "https" or platform is None:
        raise ValueError
    parts = parsed.path.split("/")
    decoded = decode_validated_path_parts(parts, min_len=5)
    if not REVISION.fullmatch(parts[4]):
        raise ValueError
    owner, repo = decoded[:2]
    if not OWNER_REPO.fullmatch(owner) or not OWNER_REPO.fullmatch(repo):
        raise ValueError
    return platform, f"{owner}/{repo}", parts[3], parts[4].lower(), parts, decoded


def parse_directory_source(url: str, *, allow_file_parent: bool = False) -> ModelDirectorySource:
    try:
        platform, repo, mode, rev, parts, decoded = _parse_pinned_base(url)
        if mode != "tree" and not (allow_file_parent and mode == "blob" and len(parts) >= 6):
            raise ValueError
        tail = decoded[4:-1] if mode == "blob" else decoded[4:]
        return ModelDirectorySource(platform, repo, rev, "/".join(tail))
    except ValueError, UnicodeError:
        raise PreparationError("invalid_model_source") from None


def parse_source(url):
    try:
        platform, repo, mode, rev, parts, decoded = _parse_pinned_base(url)
        if len(parts) < 6 or mode != "blob":
            raise ValueError
        path = "/".join(decoded[4:])
        if not path.endswith((".gguf", ".ninfer")):
            raise ValueError
        return ModelSource(platform, repo, rev, path)
    except ValueError, UnicodeError:
        raise PreparationError("invalid_model_source") from None


def validate_token_env(name):
    if name is not None and (not isinstance(name, str) or not ENVIRONMENT_NAME.fullmatch(name)):
        raise PreparationError("invalid_model_source")


def read_token_env(name: str | None, *, missing_reason: str) -> str | None:
    validate_token_env(name)
    if name is None:
        return None
    value = os.environ.get(name)
    if not value or not value.isascii() or any(ord(c) < 33 or ord(c) == 127 for c in value):
        raise PreparationError(
            missing_reason, details=failure_details("token", "token_env_missing")
        )
    return value


def _legacy_budget(value):
    """Validate the v2 record's frozen acquisition budget without constructing it."""
    if not isinstance(value, dict) or set(value) != BUDGET_KEYS:
        raise ValueError
    for key in ("total_seconds", "read_seconds", "cleanup_seconds"):
        seconds = value[key]
        try:
            valid = type(seconds) in (int, float) and math.isfinite(seconds) and seconds > 0
        except OverflowError:
            valid = False
        if not valid:
            raise ValueError
    if type(value["max_bytes"]) is not int or not 0 < value["max_bytes"] <= 20 * 1024**3:
        raise ValueError
    return value["max_bytes"]


def source_declaration(record_path, model, *, repo=None, revision=None):
    """Check only an explicitly passed record against this command's file identity."""
    if record_path is None:
        return repo if repo is not None else "local", revision
    record = read_json(record_path, MISMATCH)
    try:
        expected = {
            "definition", "parser", "platform", "repository", "revision",
            "path", "bytes", "sha256", "retrieved_at",
        }
        definition = record["definition"]
        if definition in (DEFINITION, DEFINITION_V2):
            expected.add("metadata_sha256")
            if definition == DEFINITION_V2:
                expected.add("acquisition_budget")
                if type(record["bytes"]) is not int or record["bytes"] > _legacy_budget(
                    record["acquisition_budget"]
                ):
                    raise ValueError
        elif definition != DEFINITION_V3:
            raise ValueError
        if set(record) != expected or record["parser"] != PARSER:
            raise ValueError
        host = {v: k for k, v in PLATFORMS.items()}[record["platform"]]
        source = parse_source(
            f"https://{host}/{record['repository']}/blob/"
            f"{record['revision']}/{quote(record['path'], safe='/')}"
        )
        if source.revision != record["revision"]:
            raise ValueError
        if definition != DEFINITION_V3 and not SHA256.fullmatch(record["metadata_sha256"]):
            raise ValueError
        if type(record["bytes"]) is not int or record["bytes"] != model.size:
            raise ValueError
        if (
            not SHA256.fullmatch(record["sha256"])
            or (model.sha256 and record["sha256"] != model.sha256)
            or not model.unchanged()
        ):
            raise ValueError
        datetime.strptime(record["retrieved_at"], "%Y-%m-%dT%H:%M:%SZ")
        if (repo is not None and repo != source.repository) or (
            revision is not None and revision != source.revision
        ):
            raise ValueError
    except ValueError, KeyError, TypeError, AttributeError, PreparationError:
        raise PreparationError(MISMATCH) from None
    return source.repository, source.revision


__all__ = [
    "BUDGET_KEYS", "DEFAULT_HF_ENDPOINT", "DEFINITION", "DEFINITION_V2", "DEFINITION_V3",
    "ENVIRONMENT_NAME", "HF_MIRROR_HOST", "MISMATCH", "ModelDirectorySource", "ModelSource",
    "OWNER_REPO", "PARSER", "PLATFORMS", "REVISION", "SHA256", "build_file_download_url",
    "build_tree_api_url", "decode_validated_path_parts", "extract_modelscope_files",
    "extract_tree_item_size", "hf_endpoint_base", "parse_directory_source",
    "parse_gguf_shard_filename", "parse_source", "platform_for_host", "read_token_env",
    "source_declaration", "validate_token_env",
]
