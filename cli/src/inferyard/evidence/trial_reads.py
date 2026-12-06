"""Single-read byte/hash cache, layout detection, and independent baseline sensor reads."""

import hashlib
from pathlib import Path

from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError, EvidenceError, UnsupportedFormat
from inferyard.evidence.formats import require_core
from inferyard.evidence.request_snapshots import require_current_sources
from inferyard.evidence.storage import local_file

SIDECARS = frozenset("environment.end.json environment.jsonl schedule.jsonl external-cpu.jsonl".split())
INPUT_FILES = {"run": "run.json", "plan": "plan.json", "selection": "selection.json", "config": "config.frozen.json", "bundle": "bundle.json"}
OBSERVATION_FILES = {
    ("parent", "prepare"): "parent.json",
    ("service_binding", "prepare"): "service-binding.json",
    ("service_reuse", "prepare"): "service-reuse.json",
    ("safety_policy", "prepare"): "safety-policy.json",
    ("environment", "start"): "environment.start.json",
    ("environment", "end"): "environment.end.json",
    ("service_properties", None): "service.props.json",
    ("engine_capabilities", "pre_idle"): "engine-capabilities.json",
    ("recovery", "post_idle"): "recovery.json",
    ("token_budgets", "prepare"): "token-budgets.v2.json",
    ("input_target_check", "prepare"): "input-target-check.json",
    ("collector", "prepare"): "collector.json",
    ("observer", "prepare"): "observer.json",
    ("boundary_observer", "prepare"): "boundary-observer.json",
    ("effective_parameters", "ordinary"): "effective-ordinary.json",
    ("effective_parameters", "stream"): "effective-stream.json",
    ("identity", None): "identity.json",
    ("safety_check", "finalizing"): "safety-check.json",
    ("execution_budget", "finalizing"): "execution-budget.json",
}
BASE_FILES = frozenset("inputs.json observations.jsonl request-bodies.jsonl events.jsonl memory.jsonl environment.jsonl schedule.jsonl".split())
_RUN_FILES = frozenset(
    "manifest.json run.json inputs.json observations.jsonl request-bodies.jsonl events.jsonl memory.jsonl "
    "plan.json selection.json config.frozen.json config.input.json config.input.toml bundle.json migration.json requests.jsonl".split()
)


def identify(reads):
    names = {p.name for p in reads.root.iterdir()} | set((reads.manifest or {}).get("files", {}))
    require_current_sources(reads.root, names)
    declared = (reads.manifest or {}).get("evidence_layout_version")
    if "inputs.json" in names:
        env = reads.checked_json("inputs.json")
        if type(env) is not dict or type(env.get("evidence_layout_version")) is not int:
            raise EvidenceError("invalid_evidence_layout")
        ver = env["evidence_layout_version"]
        if reads.manifest is not None and (type(declared) is not int or declared != ver):
            raise EvidenceError("evidence_layout_conflict")
        if ver != 2:
            raise UnsupportedFormat("run.evidence_layout_version", ver, (2,))
        legacy = set(INPUT_FILES.values()) | set(OBSERVATION_FILES.values()) | {"config.input.json", "config.input.toml"}
        if names & legacy or any(n.endswith(".request.json") or n.startswith("client-http-clean-") for n in names):
            raise EvidenceError("mixed_evidence_layout")
        if reads.manifest is not None and not BASE_FILES.issubset(reads.manifest["files"]):
            raise EvidenceError("incomplete_layout_manifest")
        return 2
    if declared is not None:
        if type(declared) is not int:
            raise EvidenceError("invalid_evidence_layout")
        if declared != 2:
            raise UnsupportedFormat("run.evidence_layout_version", declared, (2,))
        raise EvidenceError("evidence_layout_conflict")
    if names & {"observations.jsonl", "request-bodies.jsonl"}:
        raise EvidenceError("mixed_evidence_layout")
    if "run.json" not in names:
        raise EvidenceError("run_evidence_missing")
    require_core(reads.checked_json("run.json"), "run")
    return 1


class TrialReads:
    def __init__(self, root):
        self.root = root
        self.documents, self.hashes, self.sizes = {}, {}, {}
        self.errors, self.logs, self.record_errors = {}, {}, {}
        self.manifest = self.json("manifest.json") if self.exists("manifest.json") else None

    def exists(self, name):
        return local_file(self.root, name).exists()

    def bytes(self, name):
        try:
            raw = local_file(self.root, name).read_bytes()
        except OSError as exc:
            raise EvidenceError("invalid_original_evidence") from exc
        self.hashes[name], self.sizes[name] = hashlib.sha256(raw).hexdigest(), len(raw)
        return raw

    def json(self, name):
        if name not in self.documents:
            try:
                raw = local_file(self.root, name).read_bytes()
                self.hashes[name], self.sizes[name] = hashlib.sha256(raw).hexdigest(), len(raw)
                self.documents[name] = strict_json_loads(raw.decode("utf-8"))
            except OSError, UnicodeError, ContractError:
                self.documents[name], self.errors[name] = None, EvidenceError("invalid_json_evidence")
        return self.documents[name]

    def jsonl(self, name):
        if name in self.logs:
            return self.logs[name]
        records, tails, digest, size = [], [], hashlib.sha256(), 0
        try:
            with local_file(self.root, name).open("rb") as stream:
                for line in stream:
                    digest.update(line)
                    if not line.endswith(b"\n"):
                        tails.append(f"truncated_tail_at_byte:{size}")
                    else:
                        try:
                            rec = strict_json_loads(line.decode("utf-8"))
                            if not isinstance(rec, dict):
                                raise EvidenceError("invalid_jsonl_record")
                            records.append(rec)
                        except (UnicodeError, ContractError, EvidenceError) as exc:
                            self.record_errors.setdefault(name, exc)
                            self.errors[name] = EvidenceError("corrupt_jsonl_evidence")
                    size += len(line)
        except OSError, UnicodeError, ContractError:
            self.errors[name] = EvidenceError("corrupt_jsonl_evidence")
            return records, tails
        self.hashes[name], self.sizes[name] = digest.hexdigest(), size
        self.logs[name] = records, tails
        return records, tails

    def observed(self):
        return {n: (self.sizes[n], d) for n, d in self.hashes.items()}

    def check_input_errors(self):
        for name, error in self.errors.items():
            if name not in SIDECARS:
                raise error

    def checked_json(self, name):
        val = self.json(name)
        if name in self.errors:
            raise self.errors[name]
        return val

    def checked_jsonl(self, name):
        val = self.jsonl(name)
        if name in self.errors:
            err = self.record_errors.get(name)
            raise err if isinstance(err, EvidenceError) else self.errors[name]
        return val

    def preload(self, manifest_files):
        for name in ("identity.json", "environment.start.json", "environment.end.json", "service.props.json", "collector.json", "token-budgets.json", "token-budgets.v2.json"):
            if name in manifest_files:
                self.json(name)
        for name in ("environment.jsonl", "schedule.jsonl", "external-cpu.jsonl"):
            if name in manifest_files:
                self.jsonl(name)


def _has_run_inventory(root):
    return any(p.name in _RUN_FILES or p.name.endswith(".request.json") for p in root.iterdir())


class BaselineEvidence:
    """Read-only legacy sensor protocol; no inputs, requests, or run identity."""

    _observations = {
        ("environment", "start"): "environment.start.json",
        ("environment", "end"): "environment.end.json",
        ("collector", "prepare"): "collector.json",
        ("boundary_observer", "prepare"): "boundary-observer.json",
    }
    _logs = frozenset("environment.jsonl schedule.jsonl external-cpu.jsonl request-environment.jsonl".split())

    def __init__(self, root):
        self.root = Path(root).resolve()
        if _has_run_inventory(self.root):
            raise EvidenceError("baseline_evidence_contains_run")
        self._reads = TrialReads(self.root)

    def _observation_name(self, kind, stage, key):
        if stage is None and kind in ("collector", "boundary_observer"):
            stage = "prepare"
        if (name := self._observations.get((kind, stage))) is None or key is not None:
            raise EvidenceError("invalid_baseline_observation_query")
        return name

    def observation(self, kind, stage=None, key=None):
        name = self._observation_name(kind, stage, key)
        return self._reads.checked_json(name) if self._reads.exists(name) else None

    def has_observation(self, kind, stage=None, key=None):
        return self.observation(kind, stage, key) is not None

    def observation_reference(self, kind, stage=None, key=None):
        if self.observation(kind, stage, key) is None:
            return None
        name = self._observation_name(kind, stage, key)
        return {"path": name, "sha256": self._reads.hashes[name]}

    def checked_jsonl(self, name):
        if name not in self._logs:
            raise EvidenceError("invalid_baseline_log_query")
        return self._reads.checked_jsonl(name)

    def log_reference(self, name):
        self.checked_jsonl(name)
        return {"path": name, "sha256": self._reads.hashes[name]}


def environment_reads(root):
    from inferyard.evidence.trial_evidence import TrialEvidence

    root = Path(root).resolve()
    return TrialEvidence(root) if _has_run_inventory(root) else BaselineEvidence(root)
