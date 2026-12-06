"""Closed observation slots and single-pass prepared request index for layout 2."""

import hashlib

from inferyard.contracts.engine_profiles import observes_before_idle
from inferyard.contracts.schemas_layout import OBSERVATION_RECORD, OBSERVATION_STAGES
from inferyard.contracts.validation import strict_json_loads, validate_document, validate_value
from inferyard.errors import ContractError, EvidenceError
from inferyard.evidence.storage import local_file

MULTI_STAGE = {"environment", "effective_parameters"}


def validate_query(kind, stage, key):
    if kind not in OBSERVATION_STAGES or (
        stage is not None and stage not in OBSERVATION_STAGES[kind]
    ):
        raise EvidenceError("invalid_observation_query")
    if kind == "native_clean_receipt":
        if not isinstance(key, str) or not key:
            raise EvidenceError("invalid_observation_query")
    elif key is not None:
        raise EvidenceError("invalid_observation_query")


class Observations:
    def __init__(self, evidence):
        self.evidence, self.records, self._index, self.tails = evidence, None, {}, []

    def scan(self):
        if self.records is not None:
            return
        if self.evidence.manifest is None and not self.evidence.exists("observations.jsonl"):
            self.records = []
            return
        rows, self.tails = self.evidence.checked_jsonl("observations.jsonl")
        self.evidence._container_tails["observations.jsonl"] = self.tails
        slots, records = set(), []
        for seq, row in enumerate(rows, 1):
            try:
                if self.evidence.projection:
                    validate_value(row, OBSERVATION_RECORD, "observation_record")
                else:
                    validate_document("observation_record", row)
            except ContractError as exc:
                raise EvidenceError("invalid_observation_record") from exc
            self.evidence._check_identity(row)
            if row["seq"] != seq:
                raise EvidenceError("observation_sequence_mismatch")
            kind, stage, key = row["kind"], row["stage"], row["key"]
            if kind == "service_properties":
                adapter = self.evidence.input("config")["engine"]["adapter"]
                if stage != ("pre_idle" if observes_before_idle(adapter) else "post_idle"):
                    raise EvidenceError("service_properties_stage_mismatch")
            slot = (kind, stage if kind in MULTI_STAGE else None, key)
            if slot in slots:
                raise EvidenceError("duplicate_observation_slot")
            slots.add(slot)
            records.append(row)
            self._index.setdefault((kind, key), {})[stage] = row
        self.evidence._check_sealed("observations.jsonl")
        self.records = records

    def get(self, kind, stage=None, key=None):
        validate_query(kind, stage, key)
        self.scan()
        group = self._index.get((kind, key), {})
        matches = (
            list(group.values()) if stage is None else [group[stage]] if stage in group else []
        )
        if len(matches) > 1:
            raise EvidenceError("ambiguous_observation_query")
        if matches and self.evidence.projection:
            try:
                validate_document("observation_record", matches[0])
            except ContractError as exc:
                raise EvidenceError("invalid_observation_record") from exc
        return matches[0] if matches else None


class PreparedRequests:
    """Single-pass prepared request index; bodies are re-read only by byte range."""

    def __init__(self, evidence):
        self.evidence, self.entries, self.tails, self.rows = evidence, None, [], {}

    def scan(self):
        if self.entries is not None:
            return
        if self.evidence.manifest is None and not self.evidence.exists("request-bodies.jsonl"):
            self.entries = {}
            return
        entries, digest, size, previous = {}, hashlib.sha256(), 0, 0
        try:
            with local_file(self.evidence.root, "request-bodies.jsonl").open("rb") as stream:
                for line in stream:
                    digest.update(line)
                    length = len(line)
                    if not line.endswith(b"\n"):
                        self.tails.append(f"truncated_tail_at_byte:{size}")
                    else:
                        record = strict_json_loads(line.decode("utf-8"))
                        validate_document("prepared_request", record)
                        self.evidence._check_identity(record)
                        key, ordinal = record["request_id"], record["ordinal"]
                        if key in entries or ordinal <= previous:
                            raise EvidenceError("duplicate_or_misordered_prepared_request")
                        entries[key] = (
                            size,
                            length,
                            hashlib.sha256(line).hexdigest(),
                            record["phase"],
                            record["body_sha256"],
                        )
                        previous = ordinal
                    size += length
        except (OSError, UnicodeError, ContractError) as exc:
            raise EvidenceError("invalid_prepared_request") from exc
        self.evidence._container_tails["request-bodies.jsonl"] = self.tails
        self.evidence.hashes["request-bodies.jsonl"] = digest.hexdigest()
        self.evidence.sizes["request-bodies.jsonl"] = size
        if self.tails and self.evidence.manifest is not None:
            raise EvidenceError("sealed_jsonl_truncated")
        self.evidence._check_sealed("request-bodies.jsonl")
        self.entries = entries

    def row(self, event):
        """Same verified record for every consumer of one request within this read."""
        self.scan()
        self.evidence._check_identity(event)
        request_id = event["request_id"]
        cached = self.rows.get(request_id)
        if cached is not None:
            if event["phase"] != cached["phase"]:
                raise EvidenceError("request_body_identity_mismatch")
            return cached
        row = self.record(event)
        self.rows[request_id] = row
        return row

    def record(self, event):
        self.scan()
        self.evidence._check_identity(event)
        entry = self.entries.get(event["request_id"])
        if entry is None:
            raise EvidenceError("request_snapshot_missing")
        offset, length, row_digest, phase, _ = entry
        if event["phase"] != phase:
            raise EvidenceError("request_body_identity_mismatch")
        try:
            with local_file(self.evidence.root, "request-bodies.jsonl").open("rb") as stream:
                if stream.seek(0, 2) != self.evidence.sizes["request-bodies.jsonl"]:
                    raise EvidenceError("request_body_changed")
                stream.seek(offset)
                line = stream.read(length)
        except OSError as exc:
            raise EvidenceError("request_body_changed") from exc
        if hashlib.sha256(line).hexdigest() != row_digest:
            raise EvidenceError("request_body_changed")
        return strict_json_loads(line.decode("utf-8"))
