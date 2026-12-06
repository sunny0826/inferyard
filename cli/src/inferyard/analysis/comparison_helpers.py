"""Shared explicit comparison condition, cache, and quantization helpers."""

from __future__ import annotations

from pathlib import Path

from inferyard.contracts.cache_execution import PROTOCOL as CACHE_PROTOCOL
from inferyard.contracts.engine_timing import DEFINITION as ENGINE_TIMING_DEF
from inferyard.contracts.json_digest import digest, is_hex, is_nonneg_int
from inferyard.contracts.model_lineage import validate_records
from inferyard.errors import ContractError
from inferyard.evidence.lineage_files import verify_lineage_files

_LEGACY_IDENTITY_ROLES = ("measurement", "scoring", "presentation")
_LOCATION_FLAGS = frozenset({"-m", "--model", "--host", "--port", "-a", "--alias"})
_BASE_FIELDS = (
    "base_repo",
    "base_revision",
    "base_artifacts",
    "tokenizer_sha256",
    "conversion_tool_sha256",
    "conversion_recipe_sha256",
    "quantization_tool_sha256",
)


def _require_id(cond: bool, msg: str) -> None:
    if not cond:
        raise ContractError("implementation_identity", msg)


def legacy_role_identities(value):
    """Validate archived implementation_identity records for v5/phase2.v3 replay only."""
    if value is None:
        return dict.fromkeys(_LEGACY_IDENTITY_ROLES)
    _require_id(
        type(value) is dict
        and set(value) == {"definition", *_LEGACY_IDENTITY_ROLES}
        and value["definition"] == "implementation-identity.v1",
        "invalid identity structure",
    )
    out = {}
    for role in _LEGACY_IDENTITY_ROLES:
        entry = value[role]
        _require_id(
            type(entry) is dict
            and set(entry) == {"files", "dependencies", "sha256"}
            and type(entry["files"]) is list and bool(entry["files"])
            and type(entry["dependencies"]) is list and bool(entry["dependencies"])
            and is_hex(entry["sha256"]),
            "invalid role entry",
        )
        names, deps, missing_version = [], [], False
        for row in entry["files"]:
            _require_id(
                type(row) is dict and set(row) == {"path", "sha256"}
                and type(row["path"]) is str and bool(row["path"]) and is_hex(row["sha256"]),
                "invalid file entry",
            )
            names.append(row["path"])
        for dep in entry["dependencies"]:
            ver, reason = dep.get("version"), dep.get("reason")
            _require_id(
                type(dep) is dict and set(dep) == {"name", "version", "reason"}
                and type(dep["name"]) is str and bool(dep["name"])
                and (ver is None or (type(ver) is str and bool(ver)))
                and (reason is None or (type(reason) is str and bool(reason)))
                and (ver is None) == (reason is not None),
                "invalid dependency entry",
            )
            deps.append(dep["name"])
            missing_version = missing_version or ver is None
        _require_id(
            names == sorted(set(names)) and deps == sorted(set(deps)),
            "duplicate or unordered entries",
        )
        _require_id(
            not any(".." in n.split("/") or n.startswith("/") or "\\" in n for n in names),
            "invalid relative path",
        )
        _require_id(
            entry["sha256"] == digest({k: v for k, v in entry.items() if k != "sha256"}, newline=False),
            "content digest mismatch",
        )
        out[role] = None if missing_version else entry["sha256"]
    return out


def _get(data, path):
    value = data
    for key in path.split("."):
        if not isinstance(value, dict) or key not in value:
            return None
        value = value[key]
    return value


def _known(value):
    if value in (None, "unknown", ""):
        return False
    if isinstance(value, dict):
        return bool(value) and all(_known(v) for v in value.values())
    return all(_known(v) for v in value) if isinstance(value, list) else True


def strip_flags(args, flags):
    result, skip = [], False
    for arg in args:
        if skip:
            skip = False
        elif arg in flags:
            skip = True
        elif arg.split("=", 1)[0] not in flags:
            result.append(arg)
    return result


def comparable_arguments(args):
    return strip_flags(args, _LOCATION_FLAGS)


def trial_workload(data):
    trial = next(t for t in data["plan"]["trials"] if t["trial_id"] == data["run"]["trial_id"])
    return next(
        w for w in data["plan"]["experiment"]["workloads"] if w["workload_id"] == trial["workload_id"]
    )


def cache_qualification(data, workload):
    if workload.get("cache_protocol") != CACHE_PROTOCOL:
        return ["cache_protocol_not_frozen"]
    obs = data["summary"].get("cache_observations")
    if not isinstance(obs, dict) or obs.get("definition") != "observed_prefix_reuse_sequence.v1":
        return ["cache_observations_missing"]
    policy = data["config"]["conditions"].get("cache_policy")
    if policy not in ("enabled", "disabled"):
        return ["cache_policy_unknown"]
    warmups = data["config"]["execution"].get("warmup_count")
    if not is_nonneg_int(warmups, maximum=3):
        return ["cache_warmup_history_unknown"]
    requests, rows = data.get("requests", []), obs.get("rows", [])
    probe_count = 2 if rows and rows[0].get("phase") == "probe" else 0
    phases = ["probe"] * probe_count + ["warmup"] * warmups + ["formal"] * len(requests)
    if not requests or len(rows) != len(phases):
        return ["cache_history_incomplete"]
    reasons = set()
    for i, (row, phase) in enumerate(zip(rows, phases, strict=True)):
        expected = policy == "enabled" and i != 0
        if (
            row.get("ordinal") != i + 1 or row.get("phase") != phase
            or row.get("execution_state") != "completed" or row.get("requested_reuse") is not expected
            or row.get("missing_reason") is not None or row.get("source") != ENGINE_TIMING_DEF
        ):
            reasons.add("cache_history_unknown_or_inconsistent")
        counts = [row.get(k) for k in ("cached_prompt_tokens", "processed_prompt_tokens")]
        if any(not is_nonneg_int(n, maximum=2**63 - 1) for n in counts):
            reasons.add("cache_counts_missing")
        elif not expected and counts[0] != 0:
            reasons.add("cache_reuse_contradicts_request")
        if phase == "formal":
            req = requests[i - probe_count - warmups]
            if req.get("execution_state") != "completed" or any(
                row.get(k) != req.get(k) for k in ("request_id", "case_id")
            ):
                reasons.add("cache_formal_history_mismatch")
    ids = [r.get("request_id") for r in rows]
    if any(not isinstance(k, str) or not k for k in ids) or len(set(ids)) != len(ids):
        reasons.add("cache_request_identity_ambiguous")
    return sorted(reasons)


def quantization_qualification(left, right):
    """Same-base quantization qualification requires replayed receipts and file bytes."""
    reasons, lineages, files = set(), [], []
    for label, data in (("left", left), ("right", right)):
        try:
            workload = trial_workload(data)
            lineage = workload.get("model_lineage")
            if not lineage or not workload.get("model_lineage_records"):
                reasons.add(f"{label}:lineage_or_receipts_missing")
                continue
            validate_records(workload)
            model = data["config"]["model"]
            if ("sha256" in model and lineage["output_sha256"] != model["sha256"]) or (
                lineage["packing"] != model["packing"]
            ):
                reasons.add(f"{label}:output_binding_mismatch")
            binding = data["config"].get("quantization_artifact_binding")
            if not isinstance(binding, dict) or set(binding) != {"root", "files"}:
                reasons.add(f"{label}:artifact_file_bindings_missing")
            else:
                out_ref = binding["files"].get("output") if isinstance(binding["files"], dict) else None
                try:
                    matched = isinstance(out_ref, str) and (
                        Path(binding["root"]).resolve() / out_ref
                    ).resolve() == Path(model["local_path"]).resolve()
                except OSError, RuntimeError:
                    matched = False
                if not matched:
                    reasons.add(f"{label}:output_binding_mismatch")
                verified = verify_lineage_files(workload, binding["files"], binding["root"])
                files.append({"side": label, **verified})
                if not verified["all_files_verified"]:
                    reasons.add(f"{label}:artifact_files_not_verified")
            lineages.append(lineage)
        except KeyError, StopIteration, TypeError, ContractError, OSError, ValueError:
            reasons.add(f"{label}:lineage_invalid")
    if len(lineages) != 2:
        reasons.add("two_complete_lineages_required")
    else:
        for key in _BASE_FIELDS:
            a, b = (lin[key] for lin in lineages)
            if key == "base_artifacts":
                a, b = (sorted(v, key=lambda x: x["name"]) for v in (a, b))
            if a != b:
                reasons.add(f"same_base_mismatch:{key}")
        if (
            lineages[0]["packing"] == lineages[1]["packing"]
            or lineages[0]["output_sha256"] == lineages[1]["output_sha256"]
        ):
            reasons.add("quantization_factor_not_different")
    return {
        "definition": "same_base_quantization.v1",
        "eligible": not reasons,
        "reasons": sorted(reasons),
        "file_verification": files,
        "limitations": [
            "local_file_and_receipt_identity_not_author_authentication",
            "performance_qualification_is_separate",
        ],
    }


def verified_tokenizer_equal(left, right, qualification_result):
    """Consume this comparison's verified qualification; do not reopen lineage files."""
    if not qualification_result or qualification_result.get("eligible") is not True:
        return False
    pairs = [
        (
            trial_workload(d).get("model_lineage", {}).get("tokenizer_sha256"),
            d["config"]["model"].get("template_sha256"),
        )
        for d in (left, right)
    ]
    return bool(pairs[0][0] and pairs[0][0] == pairs[1][0] and pairs[0][1] and pairs[0][1] == pairs[1][1])
