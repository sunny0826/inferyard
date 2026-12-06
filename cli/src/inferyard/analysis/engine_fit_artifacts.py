"""Sealed engine-fit artifact layout, manifest, offline reads, and descriptive metrics."""

import hashlib
from pathlib import Path
from stat import S_ISREG

from inferyard.analysis.engine_fit_validation import fields, require
from inferyard.contracts.json_digest import is_hex
from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.formats import require_core

RUN_FILES = ("plan.json", "run.json", "requests.json")
COMPARISON_FILES = ("comparison.json",)
DEFINITION = "engine_fit_manifest.v3"
LEGACY_V2_DEFINITION = "engine_fit_manifest.v2"


def sha256_hex(content):
    return hashlib.sha256(content).hexdigest()


def require_directory(path):
    path = Path(path)
    require(not path.is_symlink() and path.is_dir(), "unsafe_directory")
    return path


def entry_path(root, name):
    path = root / name
    require(not path.is_symlink() and (not path.exists() or path.is_file()), "unsafe_file")
    return path


def read_entry(root, name):
    try:
        return entry_path(root, name).read_bytes()
    except OSError as exc:
        raise EvidenceError("engine_fit_missing_file") from exc


def manifest_present(root):
    try:
        entry = (root / "manifest.json").lstat()
    except FileNotFoundError:
        return False
    except OSError as exc:
        raise EvidenceError("engine_fit_missing_file") from exc
    require(S_ISREG(entry.st_mode), "unsafe_file")
    return True


def decode_json_bytes(content):
    try:
        result = strict_json_loads(content.decode("utf-8"))
        pending = [result]
        while pending:
            item = pending.pop()
            if isinstance(item, str):
                item.encode("utf-8", "strict")
            elif isinstance(item, dict):
                pending.extend((*item.keys(), *item.values()))
            elif isinstance(item, list):
                pending.extend(item)
        return result
    except (UnicodeError, ContractError) as exc:
        raise EvidenceError("engine_fit_invalid_json") from exc


def manifest_document(blobs, kind, *, definition=DEFINITION):
    return {
        "schema_version": 3,
        "definition": definition,
        "kind": kind,
        "files": {name: sha256_hex(content) for name, content in blobs.items()},
    }


def load_manifest(root):
    content = read_entry(root, "manifest.json")
    manifest = decode_json_bytes(content)
    fields(manifest, {"schema_version", "definition", "kind", "files"}, "manifest_fields")
    require(manifest["kind"] in ("run", "comparison"), "manifest_kind")
    definition = manifest["definition"]
    if type(definition) is not str:
        raise EvidenceError("engine_fit_manifest_definition")
    if definition not in (DEFINITION, LEGACY_V2_DEFINITION):
        raise UnsupportedFormat("engine-fit manifest", definition, (DEFINITION,))
    base = RUN_FILES if manifest["kind"] == "run" else COMPARISON_FILES
    names = (*base, "report.html") if definition == LEGACY_V2_DEFINITION else base
    fields(manifest["files"], set(names), "manifest_files")
    for digest in manifest["files"].values():
        require(is_hex(digest), "manifest_hash")
    blobs = {name: read_entry(root, name) for name in names}
    require(
        manifest["files"] == {name: sha256_hex(raw) for name, raw in blobs.items()},
        "hash_mismatch",
    )
    require_core(manifest, "engine-fit manifest")
    return manifest, {**blobs, "manifest.json": content}


def _observation(values, operation, missing_reason, *, require_all=False):
    present = [v for v in values if v is not None]
    missing = not present or (require_all and len(present) != len(values))
    return {
        "value": None if missing else operation(present),
        "reason": missing_reason if missing else None,
        "sample_count": len(present),
        "expected_count": len(values),
    }


def _median(values):
    ordered = sorted(values)
    mid = len(ordered) // 2
    return ordered[mid] if len(ordered) % 2 else ordered[mid - 1] / 2 + ordered[mid] / 2


def observations(data):
    """Descriptive diagnostic observations, with no ranking or qualification claims."""
    completed = [row["response"] for row in data["requests"] if row["status"] == "completed"]
    resources = data["run"]["resources"]
    return {
        "client_elapsed_median_ms": _observation(
            [r["elapsed_ms"] for r in completed], _median, "no_completed_requests"
        ),
        "client_first_content_median_ms": _observation(
            [r["first_content_ms"] for r in completed], _median, "no_observed_content"
        ),
        "endpoint_completion_tokens_total": _observation(
            [r["completion_tokens"] for r in completed],
            sum,
            "incomplete_endpoint_usage" if completed else "no_completed_requests",
            require_all=True,
        ),
        "boundary_process_tree_rss_max_bytes": _observation(
            [r["process_tree_rss_bytes"] for r in resources], max, "no_observed_process_tree_rss"
        ),
        "boundary_memory_available_min_bytes": _observation(
            [r["memory_available_bytes"] for r in resources],
            min,
            "no_observed_available_memory",
        ),
    }
