"""Build and verify physical byte references, including container members."""

import hashlib
import os
import re
import stat
from ntpath import isreserved
from pathlib import Path

from inferyard._io import sha256_bytes
from inferyard.contracts.local_engines import CONVERSION, LINEAGE, RECORDS, parse_record, validate_records
from inferyard.contracts.schemas_evidence_reference import EVIDENCE_REFERENCE
from inferyard.contracts.validation import json_bytes, validate_value
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.storage import local_file, read_json, sha256_file
from inferyard.platforms.platform_io import open_nofollow, plain_path


def verify_reference(root, ref, *, reads=None, readers=None):
    from inferyard.contracts.contracts_experiment import validate_artifact_reference
    from inferyard.evidence.trial_evidence import TrialEvidence

    try:
        validate_value(ref, EVIDENCE_REFERENCE, "evidence_reference")
        validate_artifact_reference(ref, "evidence_reference.path")
    except ContractError as exc:
        raise EvidenceError("invalid_evidence_reference") from exc
    resolved_root = plain_path(Path(root).resolve())
    path = local_file(resolved_root, ref["path"])
    plain_target = plain_path(path)
    reads_root = plain_path(reads.root) if reads is not None else None
    if reads is not None and (reads_root != resolved_root or reads.projection):
        raise EvidenceError("invalid_evidence_reference")
    member = ref.get("member")
    if member is None:
        try:
            name = (
                plain_target.relative_to(reads_root).as_posix()
                if reads_root is not None
                else None
            )
            digest = reads.hashes.get(name) if reads is not None else None
            digest = digest if digest is not None else sha256_file(path)
        except OSError as exc:
            raise EvidenceError("evidence_reference_missing") from exc
        if digest != ref["sha256"]:
            raise EvidenceError("evidence_reference_hash_mismatch")
        return
    expected_name = {
        "input": "inputs.json", "observation": "observations.jsonl",
        "request": "request-bodies.jsonl",
    }[member["kind"]]
    if plain_target.name != expected_name:
        raise EvidenceError("evidence_reference_member_container_mismatch")
    if reads is not None and (reads_root != plain_target.parent or reads.projection):
        raise EvidenceError("invalid_evidence_reference")
    evidence = reads
    if evidence is None:
        if readers is None:
            evidence = TrialEvidence(plain_target.parent)
        else:
            if plain_target.parent not in readers:
                readers[plain_target.parent] = TrialEvidence(plain_target.parent)
            evidence = readers[plain_target.parent]
    if plain_path(evidence.root) != plain_target.parent or evidence.projection:
        raise EvidenceError("invalid_evidence_reference")
    if evidence.layout_version != 2:
        raise EvidenceError("evidence_reference_member_container_mismatch")
    if member["kind"] == "input":
        actual = evidence.input_reference(member["name"])
    elif member["kind"] == "observation":
        evidence._observations.scan()
        records = evidence._observations.records
        row = records[member["seq"] - 1] if member["seq"] <= len(records) else None
        actual = None
        if row is not None:
            actual = evidence.observation_reference(row["kind"], row["stage"], row["key"])
    else:
        evidence._prepared.scan()
        entry = evidence._prepared.entries.get(member["request_id"])
        actual = None
        if entry:
            event = {
                **{key: evidence.input("run")[key] for key in ("run_id", "trial_id")},
                "request_id": member["request_id"], "phase": entry[3],
            }
            actual = evidence.request_reference(event)
    if actual is None or actual["member"] != member:
        raise EvidenceError("evidence_reference_member_mismatch")
    if actual["sha256"] != ref["sha256"]:
        raise EvidenceError("evidence_reference_hash_mismatch")


def file_reference(root, name):
    """Describe one saved source byte-for-byte under the evidence root."""
    return {"path": name, "sha256": sha256_file(local_file(root, name))}


def messages_sha256(messages):
    return sha256_bytes(json_bytes(messages))


def verify_message_snapshots(root, events, reads):
    """New hash-only events require original snapshots, never reconstructed prompts."""
    from inferyard.contracts.schemas_events import MESSAGES
    from inferyard.evidence.trial_evidence import TrialEvidence

    evidence = reads if isinstance(reads, TrialEvidence) else TrialEvidence(root)
    for event in events:
        if event["event_type"] != "request_started":
            continue
        body = event["data"]["body"]
        if "messages_sha256" not in body and evidence.layout_version == 1:
            continue
        snapshot = evidence.request_body(event)
        if evidence.layout_version == 1:
            if type(snapshot) is not dict or "messages" not in snapshot:
                raise EvidenceError("request_snapshot_messages_invalid")
            try:
                validate_value(snapshot["messages"], MESSAGES, "request.messages")
            except ContractError as exc:
                raise EvidenceError("request_snapshot_messages_invalid") from exc
        expected = body.get("messages_sha256") or messages_sha256(body["messages"])
        if messages_sha256(snapshot["messages"]) != expected:
            raise EvidenceError("request_messages_hash_mismatch")


def snapshot_filename(run_id, phase, ordinal):
    if (
        not isinstance(run_id, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", run_id)
        or phase not in ("probe", "warmup", "formal") or type(ordinal) is not int or ordinal <= 0
    ):
        raise EvidenceError("invalid_request_snapshot_identity")
    name = f"{run_id}__{ordinal:06d}__{phase}.request.json"
    if isreserved(name):
        raise EvidenceError("invalid_request_snapshot_identity")
    if len(name.encode("ascii")) > 255:
        raise EvidenceError("request_snapshot_filename_too_long")
    return name


def snapshot_name_for_event(root, event, manifest=None):
    request_id, run_id, phase = event["request_id"], event["run_id"], event["phase"]
    match = re.fullmatch(rf"{re.escape(run_id)}(?P<sep>[:-]){re.escape(phase)}(?P=sep)([1-9][0-9]*)", request_id)
    if match is None:
        return "unbound-" + sha256_bytes(request_id.encode()) + ".request.json"
    return snapshot_filename(run_id, phase, int(match[2]))


def require_current_sources(root, manifest=None):
    names = set(manifest or {}) | {path.name for path in root.iterdir()}
    for name in names:
        leaf = name.rsplit("/", 1)[-1]
        if (
            name in ("migration.json", "requests.jsonl", "token-budgets.json")
            or (leaf.endswith(".request.json") and not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*__[0-9]{6,}__(probe|warmup|formal)\.request\.json", leaf))
            or name == "request-files"
        ):
            if name.endswith(".json") and local_file(root, name).exists():
                read_json(local_file(root, name))
            raise UnsupportedFormat("run.source", name, ("current original evidence",))


def fingerprint(info):
    creation = info.st_birthtime_ns if os.name == "nt" else info.st_ctime_ns
    return (info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, creation)


def verify_file(root, reference, expected):
    result = {"expected_sha256": expected, "sha256": None, "bytes": None, "status": "unknown"}
    if reference is None:
        return {**result, "reason": "file_binding_missing"}
    if not isinstance(reference, str) or not reference:
        raise ContractError("lineage.files", "requires nonempty relative file paths")
    relative = Path(reference)
    if relative.is_absolute() or ".." in relative.parts:
        raise ContractError("lineage.files", "file path escapes root")
    root = Path(root).resolve()
    try:
        path = (root / relative).resolve()
        if not path.is_relative_to(root):
            raise ContractError("lineage.files", "file path escapes root")
        fd = open_nofollow(path, os.O_RDONLY | getattr(os, "O_NONBLOCK", 0))
        before = os.fstat(fd)
        if not stat.S_ISREG(before.st_mode):
            os.close(fd)
            return {**result, "reason": "not_regular_file"}
        with os.fdopen(fd, "rb") as stream:
            digest_val = hashlib.file_digest(stream, "sha256").hexdigest()
            after = os.fstat(stream.fileno())
            linked = path.stat(follow_symlinks=False)
        if fingerprint(before) != fingerprint(after) or fingerprint(after) != fingerprint(linked):
            return {**result, "reason": "file_changed_during_hash"}
    except FileNotFoundError:
        return {**result, "reason": "file_missing_or_removed"}
    except OSError, RuntimeError:
        return {**result, "reason": "file_unreadable"}
    return {
        **result, "sha256": digest_val, "bytes": after.st_size,
        "status": "verified" if digest_val == expected else "mismatch",
        "reason": None if digest_val == expected else "file_hash_mismatch",
    }


def verify_lineage_files(workload, bindings, root):
    declaration, records = workload.get("model_lineage"), workload.get("model_lineage_records")
    validate_value(declaration, LINEAGE, "lineage.declaration")
    validate_value(records, RECORDS, "lineage.records")
    validate_records(workload)
    expected = {"base:" + a["name"]: a["sha256"] for a in declaration["base_artifacts"]}
    for key in ("tokenizer", "conversion_tool", "conversion_recipe", "quantization_tool", "quantization_recipe", "output"):
        expected[key] = declaration[key + "_sha256"]
    expected["intermediate"] = parse_record(records["conversion"], CONVERSION)["output_sha256"]
    if not isinstance(bindings, dict) or set(bindings) - set(expected):
        raise ContractError("lineage.files", "unknown file binding")
    rows = [{"artifact": key, **verify_file(root, bindings.get(key), dig)} for key, dig in sorted(expected.items())]
    return {
        "definition": "local_lineage_file_identity.v1",
        "workload_sha256": sha256_bytes(json_bytes(workload)),
        "bindings_sha256": sha256_bytes(json_bytes(bindings)),
        "files": rows,
        "all_files_verified": all(row["status"] == "verified" for row in rows),
        "lineage_authenticated": False, "comparison_eligible": False,
        "limitations": [
            "file_bytes_match_declared_hashes_only",
            "does_not_prove_execution_or_repository_revision_membership",
            "does_not_authenticate_receipt_author_or_tool_behavior",
            "no_quantization_comparison_authorization",
        ],
    }
