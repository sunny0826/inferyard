"""Hash-bound runtime snapshots preserve host paths when a plan package moves."""

import hashlib
import tomllib
from copy import deepcopy
from pathlib import Path

from inferyard.config.loader import (
    LoadedConfig,
    bundle_document_for_sha,
    path_fields,
    read_document,
    validate_runtime_config,
)
from inferyard.contracts.schemas import CONFIG_DEFAULTS
from inferyard.contracts.validation import (
    Document,
    json_bytes,
    strict_json_loads,
    validate_document,
)
from inferyard.errors import ContractError, EvidenceError
from inferyard.evidence.formats import require_core, require_input


def normalized_config(raw, filename, source_directory, bundle_path):
    """Resolve external runtime paths at freeze time; corpus stays package-relative."""
    try:
        config = (
            tomllib.loads(raw.decode())
            if filename.endswith(".toml")
            else strict_json_loads(raw.decode())
        )
    except (UnicodeError, tomllib.TOMLDecodeError) as exc:
        raise ContractError("plan.config", "invalid source encoding or TOML") from exc
    if filename.endswith(".toml"):
        require_input(config, "config")
        validate_document("config_input", config)
        for section, defaults in CONFIG_DEFAULTS.items():
            target = config.setdefault(section, {})
            for key, value in defaults.items():
                if key not in target:
                    target[key] = deepcopy(value)
    validate_runtime_config(config)
    origin = Path(source_directory)
    for section, key in path_fields(config):
        if config["engine"]["adapter"] in ("kvmem", "ninfer"):
            from pathlib import PureWindowsPath

            if PureWindowsPath(config[section][key]).is_absolute():
                continue
        config[section][key] = str((origin / config[section][key]).resolve())
    if "component_ledger_path" in config["model"] and config["engine"]["adapter"] not in (
        "kvmem",
        "ninfer",
    ):
        config["model"]["component_ledger_path"] = str(
            (origin / config["model"]["component_ledger_path"]).resolve()
        )
    for key in ("parameter_evidence", "service_evidence"):
        config["evidence"][key] = [
            str((origin / value).resolve()) for value in config["evidence"][key]
        ]
    config["bundle"]["path"] = bundle_path
    return config


def runtime_snapshot(workload, raw, source_directory):
    config = normalized_config(
        raw, workload["config"]["path"], source_directory, workload["bundle"]["path"]
    )
    content = json_bytes(config)
    digest = hashlib.sha256(content).hexdigest()
    return dict(
        workload_id=workload["workload_id"],
        source_directory=str(source_directory),
        config=dict(path=f"runtime-configs/{digest}.json", sha256=digest),
    ), content


def source_bytes(root, reference):
    path = root / reference["path"]
    if not path.resolve().is_relative_to(root.resolve()):
        raise EvidenceError("plan_reference_escapes_input_directory")
    raw = read_document(path)
    if hashlib.sha256(raw).hexdigest() != reference["sha256"]:
        raise EvidenceError("plan_source_hash_mismatch")
    return path, raw


def validate_workload_inputs(workload, config, bundle, *, experiment_profile=None):
    from inferyard.contracts.position_cases import validate_position_cases
    from inferyard.config.context_speed_profile import classify_workload_inputs
    from inferyard.contracts.cache_execution import validate_inputs as validate_cache
    from inferyard.contracts.fixed_output import validate_inputs
    from inferyard.contracts.model_lineage import validate_lineage

    classify_workload_inputs(workload, config, bundle, experiment_profile=experiment_profile)
    if config["engine"]["adapter"] in ("kvmem", "ninfer") and (
        workload["purpose"] != "quality" or workload["protocol"]["kind"] != "fixed"
    ):
        raise ContractError("workload", "lab adapters currently support fixed serial quality text")
    validate_inputs(workload, config, bundle)
    validate_cache(workload, config)
    validate_lineage(workload, config)
    validate_position_cases(workload, bundle)
    if config["bundle"]["version"] != bundle["version"]:
        raise ContractError("experiment.workloads.bundle", "config and bundle version differ")
    ids = {c["case_id"] for c in bundle["cases"]}
    if not set(workload["protocol"]["case_ids"]).issubset(ids):
        raise ContractError("experiment.workloads.protocol.case_ids", "case absent from bundle")
    if workload["output_budget_tokens"] != config["generation"]["max_tokens"]:
        raise ContractError("experiment.workloads.output_budget_tokens", "differs from config")
    target = workload["input_target_tokens"] or 0
    if (
        target + workload.get("input_tolerance_tokens", 0) + workload["output_budget_tokens"]
        > config["conditions"]["context_size"]
    ):
        raise ContractError("experiment.workloads", "declared context budget exceeded")
    if workload["timeout_seconds"] != config["execution"]["timeout_seconds"]:
        raise ContractError("experiment.workloads.timeout_seconds", "differs from config")
    if workload["purpose"] == "quality" and bundle.get("task_protocol") == "performance":
        raise ContractError("experiment.workloads.purpose", "performance corpus has no quality")


_FROZEN_PLAN_CACHE: dict[
    tuple[str, int, int, int, int],
    tuple[
        tuple[tuple[Path, tuple[int, int, int, int]], ...],
        Document,
        dict[str, LoadedConfig],
        dict[str, bytes],
    ],
] = {}


def _file_stamp(target: Path) -> tuple[int, int, int, int] | None:
    try:
        st = target.stat()
        return (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
    except OSError:
        return None


def read_frozen_plan_with_artifacts(path) -> tuple[dict, dict[str, LoadedConfig], dict[str, bytes]]:
    """Verify all frozen inputs without accessing the original source directory."""
    plan_file = Path(path).resolve()
    plan_st = _file_stamp(plan_file)
    cache_key = (str(plan_file), *plan_st) if plan_st is not None else None
    if cache_key is not None and (cached := _FROZEN_PLAN_CACHE.get(cache_key)) is not None:
        stamps, plan_doc, cached_loaded, cached_artifacts = cached
        if all(_file_stamp(p) == expected for p, expected in stamps):
            return plan_doc.to_dict(), dict(cached_loaded), dict(cached_artifacts)

    root = plan_file.parent
    plan = strict_json_loads(read_document(plan_file).decode())
    if type(plan) is not dict or type(plan.get("schema_version")) is not int:
        raise EvidenceError("invalid_artifact_version")
    if "plan_sha256" in plan:
        from inferyard.contracts.plan_math import plan_hash

        digest = plan["plan_sha256"]
        if (
            type(digest) is not str
            or len(digest) != 64
            or any(c not in "0123456789abcdef" for c in digest)
            or digest != plan_hash(plan)
        ):
            raise EvidenceError("plan_content_hash_mismatch")
    if "experiment" in plan:
        experiment = plan["experiment"]
        if type(experiment) is not dict or type(experiment.get("schema_version")) is not int:
            raise EvidenceError("invalid_artifact_version")
        if experiment["schema_version"] != plan["schema_version"]:
            raise EvidenceError("plan_version_conflict")
    require_core(plan, "plan")
    require_core(plan["experiment"], "experiment")
    validate_document("plan", plan)
    if not plan["runtime_bindings"]:
        raise EvidenceError("plan_runtime_bindings_missing")
    from inferyard.config.planning import compile_plan

    if plan["trials"] != compile_plan(plan["experiment"])["trials"]:
        raise EvidenceError("plan_trials_differ_from_frozen_expansion")
    workloads = {w["workload_id"]: w for w in plan["experiment"]["workloads"]}
    loaded = {}
    artifacts: dict[str, bytes] = {}
    tracked_files: dict[Path, None] = {}
    position_families = {}
    bundle_documents: dict[str, Document] = {}
    from inferyard.contracts.position_cases import register_position_families

    for binding in plan["runtime_bindings"]:
        workload = workloads[binding["workload_id"]]
        cfg_file, raw = source_bytes(root, workload["config"])
        bnd_file, bundle_raw = source_bytes(root, workload["bundle"])
        artifacts[workload["config"]["path"]] = raw
        artifacts[workload["bundle"]["path"]] = bundle_raw
        tracked_files[cfg_file.resolve()] = None
        tracked_files[bnd_file.resolve()] = None
        bundle_sha = workload["bundle"]["sha256"]
        document = bundle_documents.get(bundle_sha) or bundle_document_for_sha(bundle_sha)
        if document is None:
            bundle = strict_json_loads(bundle_raw.decode())
            require_core(bundle, "bundle")
            document = Document.parse("bundle", bundle)
        bundle_documents[bundle_sha] = document
        bundle = document.to_dict()
        snap_file, snapshot_raw = source_bytes(root, binding["config"])
        artifacts[binding["config"]["path"]] = snapshot_raw
        tracked_files[snap_file.resolve()] = None
        snapshot = strict_json_loads(snapshot_raw.decode())
        expected = normalized_config(
            raw, workload["config"]["path"], binding["source_directory"], workload["bundle"]["path"]
        )
        if json_bytes(snapshot) != json_bytes(expected):
            legacy = deepcopy(expected)
            source = (
                tomllib.loads(raw.decode())
                if workload["config"]["path"].endswith(".toml")
                else strict_json_loads(raw.decode())
            )
            if "component_ledger_path" in source["model"]:
                legacy["model"]["component_ledger_path"] = source["model"]["component_ledger_path"]
            if json_bytes(snapshot) != json_bytes(legacy):
                raise EvidenceError("plan_runtime_snapshot_differs_from_source")
        validate_workload_inputs(
            workload, snapshot, bundle, experiment_profile=plan["experiment"].get("profile")
        )
        register_position_families(workload, bundle, position_families)
        config = deepcopy(expected)
        config["bundle"]["path"] = str(root / workload["bundle"]["path"])
        loaded[workload["workload_id"]] = LoadedConfig(
            root / binding["config"]["path"],
            Document.parse("config", config),
            document,
            source_data=raw,
            source_media_type="application/toml"
            if workload["config"]["path"].endswith(".toml")
            else "application/json",
        )

    if cache_key is not None and _file_stamp(plan_file) == plan_st:
        stamps = []
        all_ok = True
        for tf in tracked_files:
            ts = _file_stamp(tf)
            if ts is None:
                all_ok = False
                break
            stamps.append((tf, ts))
        if all_ok:
            plan_doc = Document.parse("plan", plan)
            _FROZEN_PLAN_CACHE.pop(cache_key, None)
            _FROZEN_PLAN_CACHE[cache_key] = (
                tuple(stamps),
                plan_doc,
                dict(loaded),
                dict(artifacts),
            )
            while len(_FROZEN_PLAN_CACHE) > 16:
                _FROZEN_PLAN_CACHE.pop(next(iter(_FROZEN_PLAN_CACHE)))
    return plan, loaded, artifacts


def read_frozen_plan(path):
    plan, loaded, _ = read_frozen_plan_with_artifacts(path)
    return plan, loaded
