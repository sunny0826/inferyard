"""Command-local batch state, not an offline integrity or measurement verification."""

import hashlib
import os

from inferyard.analysis.duration_ledger import duration_summary
from inferyard.analysis.trial_summary import trial_summary
from inferyard.contracts.validation import strict_json_loads, validate_document
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.event_ledger import (
    PROJECTION_EVENTS,
    reduce_events,
    service_drain,
    validate_capacity_stop,
)
from inferyard.evidence.formats import require_core
from inferyard.evidence.lab import verify_lab
from inferyard.evidence.request_snapshots import require_current_sources
from inferyard.evidence.storage import local_file
from inferyard.evidence.trial_evidence import TrialEvidence, cached_projection_evidence

_FIELDS = ("case_id", "execution_state", "category", "quality_state", "score", "t_send_ns", "t_terminal_ns")


def _manifest(root, reads):
    if reads.manifest is None and "manifest.json" not in reads.errors:
        return ["manifest_missing_unsealed_run"]
    if "manifest.json" in reads.errors:
        raise reads.errors["manifest.json"]
    m = reads.manifest
    if type(m) is not dict or m.get("sealed") is not True or type(m.get("files")) is not dict:
        raise EvidenceError("invalid_manifest")
    for name, info in m["files"].items():
        if name == "manifest.json" or type(info) is not dict:
            raise EvidenceError("invalid_manifest_entry")
        path = local_file(root, name)
        if name not in ("summary.json", "report.html") and (not path.is_file() or path.stat().st_size != info.get("bytes")):
            raise EvidenceError("original_evidence_hash_mismatch")
    require_core(m, "manifest")
    try:
        validate_document("manifest", m)
    except ContractError as exc:
        raise EvidenceError("invalid_manifest") from exc
    if "requests.jsonl" in m["files"]:
        raise UnsupportedFormat("run.source", "requests.jsonl", ("events.jsonl",))
    return []


def _events(root, reads, retained, tails):
    digest, size, corrupt = hashlib.sha256(), 0, False
    try:
        with local_file(root, "events.jsonl").open("rb") as stream:
            for line in stream:
                digest.update(line)
                if not line.endswith(b"\n"):
                    tails.append(f"truncated_tail_at_byte:{size}")
                else:
                    try:
                        record = strict_json_loads(line.decode("utf-8"))
                        if type(record) is not dict:
                            raise ContractError("record", "invalid_jsonl_record")
                    except UnicodeError, ContractError:
                        corrupt = True
                    else:
                        if not corrupt:
                            if type(record.get("event_type")) is str and record["event_type"] in PROJECTION_EVENTS:
                                retained.append(record)
                            yield record
                size += len(line)
    except OSError as exc:
        raise EvidenceError("corrupt_jsonl_evidence") from exc
    reads.hashes["events.jsonl"], reads.sizes["events.jsonl"] = digest.hexdigest(), size
    if corrupt:
        info = (reads.manifest or {}).get("files", {}).get("events.jsonl")
        if info and (info["sha256"] != digest.hexdigest() or info["bytes"] != size):
            raise EvidenceError("original_evidence_hash_mismatch")
        raise EvidenceError("corrupt_jsonl_evidence")


def _memory_tail(root):
    try:
        with local_file(root, "memory.jsonl").open("rb") as stream:
            if stream.seek(0, os.SEEK_END):
                stream.seek(-1, os.SEEK_END)
                if stream.read(1) != b"\n":
                    return ["memory_truncated_tail"]
    except OSError as exc:
        raise EvidenceError("corrupt_jsonl_evidence") from exc
    return []


def _project_rows(requests):
    return [{k: row[k] for k in _FIELDS if k in row} for row in requests]


def read_run_projection(root):
    from inferyard.analysis.ledger import _inputs, preload_inputs, read_trial

    root = root.resolve()
    reads = cached_projection_evidence(root)
    preload_inputs(reads)
    limits = _manifest(root, reads)
    files = reads.manifest["files"] if reads.manifest is not None else {}
    require_current_sources(root, files)
    documents, limits, _, workload = _inputs(root, reads, limits)
    if documents["config"].get("definition") == "local-engine-config.v1":
        meta = {}
        data = read_trial(root, metadata=meta, _reads=reads._reads)
        return {**data, "identity": meta["identity"], "manifest_sealed": meta["manifest"] is not None, "service_drain": meta.get("service_drain")}
    if reads.errors:
        raise next(iter(reads.errors.values()))
    run, selection = documents["run"], documents["selection"]
    duration = workload["protocol"] if workload["protocol"]["kind"] == "duration" else None
    retained, tails = [], []
    requests, _, stopped = reduce_events(
        _events(root, reads, retained, tails), run, selection,
        {c["case_id"]: c for c in documents["bundle"]["cases"]}, duration=duration, _projection=True,
    )
    validate_capacity_stop(documents["plan"]["experiment"], requests, stopped)
    window = duration_summary(duration, selection["case_ids"], retained, requests) if duration else None
    summary = trial_summary(run, requests, stopped, limits + tails + _memory_tail(root), window, duration)
    _, obs = verify_lab(root, documents["config"], documents["bundle"], retained, reads=reads, _projection=True)
    return {
        **documents,
        "requests": _project_rows(requests),
        "summary": summary,
        "events_sha256": reads.hashes["events.jsonl"],
        "manifest_sealed": reads.manifest is not None,
        "service_drain": service_drain(retained, sealed="events.jsonl" in files, truncated=bool(tails), observation=obs),
    }


def read_unsealed_trial(root):
    """Project an unsealed or actively running trial without finalized seal observations."""
    from inferyard.analysis.ledger import _inputs, preload_inputs, validate_samples

    root = root.resolve()
    reads = TrialEvidence(root, projection=True)
    preload_inputs(reads)
    limits = _manifest(root, reads)
    require_current_sources(root, {})
    documents, limits, _, workload = _inputs(root, reads, limits)
    reads.check_input_errors()
    reads._observations.scan()
    reads._prepared.scan()
    if reads.errors:
        raise next(iter(reads.errors.values()))
    run, selection = documents["run"], documents["selection"]
    duration = workload["protocol"] if workload["protocol"]["kind"] == "duration" else None
    retained, tails = [], []
    events = _events(root, reads, retained, tails) if reads.exists("events.jsonl") else ()
    requests, clock, stopped = reduce_events(
        events, run, selection, {c["case_id"]: c for c in documents["bundle"]["cases"]}, duration=duration, _projection=True,
    )
    validate_capacity_stop(documents["plan"]["experiment"], requests, stopped)
    window = duration_summary(duration, selection["case_ids"], retained, requests) if duration else None
    mem_tails = []
    if reads.exists("memory.jsonl"):
        samples, mem_tails = reads.checked_jsonl("memory.jsonl")
        validate_samples(samples, run, clock)
    container_tails = [f"{name}:{tail}" for name, items in reads.container_tails.items() for tail in items]
    return {
        **documents,
        "requests": _project_rows(requests),
        "summary": trial_summary(run, requests, stopped, limits + tails + mem_tails + container_tails, window, duration),
    }
