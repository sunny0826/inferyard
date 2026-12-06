"""Domain view of physical run originals, with a private read-only layout 1 adapter."""

import base64
from dataclasses import dataclass
from pathlib import Path

from inferyard.contracts.engine_profiles import observes_before_idle
from inferyard.contracts.schemas_layout import INPUT_KINDS, OBSERVATION_STAGES
from inferyard.contracts.validation import validate_document
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.observations import Observations, PreparedRequests, validate_query
from inferyard.evidence.reference import verify_reference as verify_reference
from inferyard.evidence.storage import require_core, verify_manifest_files
from inferyard.evidence.trial_reads import INPUT_FILES, OBSERVATION_FILES, TrialReads, identify


class TrialEvidence:
    def __init__(self, root, projection=False, *, _reads=None):
        self.root, self.projection = Path(root).resolve(), projection
        self._reads = TrialReads(self.root) if _reads is None else _reads
        self.manifest = self._reads.manifest
        if "manifest.json" in self._reads.errors:
            raise self._reads.errors["manifest.json"]
        if self.manifest is not None and (type(self.manifest) is not dict or type(self.manifest.get("files")) is not dict):
            raise EvidenceError("invalid_manifest")
        self.hashes, self.sizes, self.errors = self._reads.hashes, self._reads.sizes, self._reads.errors
        try:
            self.layout_version = identify(self._reads)
            if self.manifest is not None:
                require_core(self.manifest, "manifest")
        except UnsupportedFormat:
            if self.manifest is not None:
                verify_manifest_files(self.root, self.manifest, observed=self._reads.observed())
            raise
        if self.manifest is not None:
            try:
                validate_document("manifest", self.manifest)
            except ContractError as exc:
                raise EvidenceError("invalid_manifest") from exc
        self._inputs = None
        if self.layout_version == 2:
            self._inputs = self._reads.checked_json("inputs.json")
            try:
                validate_document("inputs", self._inputs)
            except ContractError as exc:
                raise EvidenceError("invalid_inputs_container") from exc
            for member in self._inputs["documents"].values():
                require_core(member["payload"], "run.input")
            self._check_sealed("inputs.json")
        self._container_tails = {}
        self._observations, self._prepared = Observations(self), PreparedRequests(self)

    @property
    def container_tails(self):
        return {n: list(ts) for n, ts in self._container_tails.items()}

    def exists(self, name):
        return self._reads.exists(name)

    def input(self, kind):
        if kind not in INPUT_KINDS:
            raise EvidenceError("invalid_input_kind")
        return self._inputs["documents"][kind]["payload"] if self.layout_version == 2 else self._reads.checked_json(INPUT_FILES[kind])

    def input_digest(self, kind):
        self.input(kind)
        return self._inputs["documents"][kind]["sha256"] if self.layout_version == 2 else self.hashes[INPUT_FILES[kind]]

    def input_reference(self, kind):
        if self.layout_version == 2:
            return self._reference("inputs.json", {"kind": "input", "name": kind, "sha256": self.input_digest(kind)})
        self.input(kind)
        return self._reference(INPUT_FILES[kind])

    def configuration_source(self):
        if self.layout_version == 2:
            src = self._inputs["configuration_source"]
            return {
                "media_type": src["media_type"] if src else None,
                "data": base64.b64decode(src["content"]) if src else None,
                "missing_reason": self._inputs["configuration_source_missing_reason"],
            }
        names = [n for n in ("config.input.json", "config.input.toml") if self.exists(n)]
        if len(names) > 1:
            raise EvidenceError("configuration_source_conflict")
        if not names:
            return {"media_type": None, "data": None, "missing_reason": "not_persisted"}
        raw = self._reads.bytes(names[0])
        self._check_sealed(names[0])
        return {"media_type": "application/toml" if names[0].endswith(".toml") else "application/json", "data": raw, "missing_reason": None}

    def _legacy_observation_name(self, kind, stage, key):
        validate_query(kind, stage, key)
        if kind == "native_clean_receipt":
            from inferyard.evidence.native import clean_receipt_name

            return clean_receipt_name(key)
        if stage is None and len(OBSERVATION_STAGES[kind]) == 1:
            stage = OBSERVATION_STAGES[kind][0]
        if kind == "service_properties":
            actual = "pre_idle" if observes_before_idle(self.input("config")["engine"]["adapter"]) else "post_idle"
            if stage is not None and stage != actual:
                return None
            stage = None
        elif kind == "identity":
            stage = None
        if (name := OBSERVATION_FILES.get((kind, stage))) is None:
            raise EvidenceError("ambiguous_observation_query")
        return name

    def observation(self, kind, stage=None, key=None):
        if self.layout_version == 2:
            rec = self._observations.get(kind, stage, key)
            return rec["payload"] if rec else None
        name = self._legacy_observation_name(kind, stage, key)
        if name is None or not self.exists(name):
            return None
        payload = self._reads.checked_json(name)
        self._check_sealed(name)
        return payload

    def has_observation(self, kind, stage=None, key=None):
        return self.observation(kind, stage, key) is not None

    def observation_keys(self, kind, stage=None):
        validate_query(kind, stage, "query" if kind == "native_clean_receipt" else None)
        if self.layout_version == 2:
            self._observations.scan()
            return [r["key"] for r in self._observations.records if r["kind"] == kind and (stage is None or r["stage"] == stage)]
        if kind != "native_clean_receipt":
            stages = (stage,) if stage is not None or kind in ("identity", "service_properties") else OBSERVATION_STAGES[kind]
            return [None for c in stages if self.has_observation(kind, c)]
        from inferyard.evidence.native import clean_receipt_name

        names = {p.name for p in self.root.glob("client-http-clean-*.json")}
        if self.manifest is not None and {n for n in self.manifest["files"] if n.startswith("client-http-clean-")} != names:
            raise EvidenceError("native_clean_receipt_inventory_mismatch")
        keys = []
        for name in sorted(names):
            receipt = self._reads.checked_json(name)
            key = receipt.get("request_id") if type(receipt) is dict else None
            if not isinstance(key, str) or not key or clean_receipt_name(key) != name or receipt.get("run_id") != self.input("run")["run_id"]:
                raise EvidenceError("native_clean_receipt_binding_mismatch")
            self._check_sealed(name)
            keys.append(key)
        return keys

    def observation_reference(self, kind, stage=None, key=None):
        if self.layout_version == 2:
            row = self._observations.get(kind, stage, key)
            return None if row is None else self._reference("observations.jsonl", {"kind": "observation", "seq": row["seq"], "sha256": row["payload_sha256"]})
        return None if self.observation(kind, stage, key) is None else self._reference(self._legacy_observation_name(kind, stage, key))

    def _legacy_request_name(self, event):
        from inferyard.evidence.reference import snapshot_name_for_event

        name = snapshot_name_for_event(self.root, event)
        if not self.exists(name):
            raise EvidenceError("request_snapshot_missing")
        if self.manifest is not None and name not in self.manifest["files"]:
            raise EvidenceError("request_snapshot_unsealed")
        return name

    def request_body(self, event):
        if self.layout_version == 2:
            return self._prepared.row(event)["body"]
        self._check_identity(event)
        name = self._legacy_request_name(event)
        body = self._reads.checked_json(name)
        self._check_sealed(name)
        return body

    def request_reference(self, event):
        if self.layout_version == 2:
            row = self._prepared.row(event)
            return self._reference("request-bodies.jsonl", {"kind": "request", "request_id": row["request_id"], "sha256": row["body_sha256"]})
        self.request_body(event)
        return self._reference(self._legacy_request_name(event))

    def log_reference(self, name):
        if not name.endswith(".jsonl"):
            raise EvidenceError("invalid_log_reference")
        self._prepared.scan() if name == "request-bodies.jsonl" and self.layout_version == 2 else self.checked_jsonl(name)
        return self._reference(name)

    def _reference(self, name, member=None):
        return {"path": name, "sha256": self.hashes[name], **({"member": member} if member is not None else {})}

    def _check_identity(self, row):
        run = self.input("run")
        if row.get("run_id") != run["run_id"] or row.get("trial_id") != run["trial_id"]:
            raise EvidenceError("evidence_record_identity_mismatch")

    def _check_sealed(self, name):
        if self.manifest is None or self.projection:
            return
        info = self.manifest["files"].get(name)
        if info is None:
            raise EvidenceError("original_evidence_unsealed")
        if info.get("sha256") != self.hashes.get(name) or info.get("bytes") != self.sizes.get(name):
            raise EvidenceError("original_evidence_hash_mismatch")

    def jsonl(self, name):
        if name == "request-bodies.jsonl" and self.layout_version == 2:
            raise EvidenceError("prepared_requests_require_identity_query")
        if self.layout_version == 2 and self.manifest is None and not self.exists(name):
            return [], []
        return self._reads.jsonl(name)

    def checked_jsonl(self, name):
        if name == "request-bodies.jsonl" and self.layout_version == 2:
            raise EvidenceError("prepared_requests_require_identity_query")
        records, tails = self._reads.checked_jsonl(name)
        if tails and self.manifest is not None and self.layout_version == 2:
            raise EvidenceError("sealed_jsonl_truncated")
        return records, tails

    def observed(self):
        return self._reads.observed()

    def check_input_errors(self):
        self._reads.check_input_errors()

    def preload(self, manifest_files):
        if self.layout_version == 1:
            self._reads.preload(manifest_files)
        elif not self.projection:
            self._observations.scan()
            self._prepared.scan()
            for name in ("environment.jsonl", "schedule.jsonl", "external-cpu.jsonl"):
                if name in manifest_files:
                    self.jsonl(name)


_PROJECTION_CACHE: dict[tuple, TrialEvidence] = {}
_PROJECTION_STAMP_FILES = (
    "manifest.json", "inputs.json", "observations.jsonl", "events.jsonl",
    "memory.jsonl", "environment.jsonl", "schedule.jsonl", "external-cpu.jsonl", "request-bodies.jsonl",
)


def _projection_stamps(root: Path) -> tuple | None:
    stamps = []
    try:
        for name in _PROJECTION_STAMP_FILES:
            target = root / name
            if target.is_symlink():
                return None
            try:
                st = target.stat()
                stamps.append((name, st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns))
            except FileNotFoundError:
                stamps.append((name, None))
    except OSError:
        return None
    return tuple(stamps)


def cached_projection_evidence(root) -> TrialEvidence:
    resolved = Path(root).resolve()
    stamps = _projection_stamps(resolved)
    cache_key = (str(resolved), stamps) if stamps is not None else None
    if cache_key is not None and (cached := _PROJECTION_CACHE.get(cache_key)) is not None:
        return cached
    ev = TrialEvidence(resolved, projection=True)
    if (
        cache_key is not None and ev.layout_version == 2
        and isinstance(ev.manifest, dict) and ev.manifest.get("sealed") is True
        and not ev.errors and _projection_stamps(resolved) == stamps
    ):
        _PROJECTION_CACHE.pop(cache_key, None)
        _PROJECTION_CACHE[cache_key] = ev
        while len(_PROJECTION_CACHE) > 32:
            _PROJECTION_CACHE.pop(next(iter(_PROJECTION_CACHE)))
    return ev


@dataclass(frozen=True, slots=True)
class EngineCapabilities:
    prism_definition: bool
    sealed: bool

    @property
    def verified(self):
        return self.prism_definition and self.sealed


def observation_sealed(reads, kind, manifest, *, stage=None, key=None):
    """A real logical member must exist in a sealed physical original."""
    if manifest is None:
        return False
    try:
        reference = reads.observation_reference(kind, stage=stage, key=key)
    except EvidenceError as exc:
        if str(exc) == "original_evidence_unsealed":
            return False
        raise
    return reference is not None and reference["path"] in manifest


def bound_capabilities(root, manifest, *, reads=None):
    from inferyard.adapters.prism import BUILD
    from inferyard.contracts.engine_profiles import matches_prism_build

    own_reads = reads is None
    reads = reads if reads is not None else TrialEvidence(root)
    try:
        props = reads.observation("service_properties") or {}
    except EvidenceError as exc:
        if str(exc) == "original_evidence_unsealed" or (own_reads and str(exc) == "original_evidence_hash_mismatch"):
            return EngineCapabilities(False, False)
        raise
    build_info = props.get("build_info") if type(props) is dict else None
    prism_ok = build_info == BUILD
    if not prism_ok and isinstance(build_info, str):
        try:
            cfg = reads.input("config")
        except EvidenceError:
            cfg = None
        if isinstance(cfg, dict) and isinstance((eng := cfg.get("engine")), dict) and eng.get("adapter") == "prism_llama_server_v1":
            prism_ok = matches_prism_build(eng.get("release"), build_info)
    return EngineCapabilities(prism_ok, observation_sealed(reads, "service_properties", manifest))
