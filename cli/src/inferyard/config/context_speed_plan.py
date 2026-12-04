"""Construct the unique speed preset using the existing plan freeze interface."""

import hashlib
from copy import deepcopy
from pathlib import Path
from tempfile import TemporaryDirectory

from inferyard.config.bundle import require_review
from inferyard.config.context_speed_profile import classify_workload_inputs
from inferyard.contracts.context_speed_profile import CASES, PROFILE
from inferyard.config.planning import prepare_plan, write_plan
from inferyard.config.single_plan import compile_single_plan
from inferyard.errors import ContractError
from inferyard.contracts.validation import Document, json_bytes


def experiment_for(config, bundle):
    context = config["conditions"]["context_size"]
    if context not in CASES:
        raise ContractError("context_speed.profile", "context_unsupported")
    bundle_dict = bundle.to_dict() if type(bundle) is Document and bundle.kind == "bundle" else bundle
    experiment = deepcopy(compile_single_plan(config, bundle)["experiment"])
    experiment.update(profile=PROFILE, name="Context speed measurement")
    workload = experiment["workloads"][0]
    workload.update(
        workload_id="context-speed",
        repeats=5,
        output_mode="strict_fixed_length",
        protocol={"kind": "fixed", "case_ids": [CASES[context]]},
    )
    timeout = config["execution"]["timeout_seconds"]
    overhead = 3 * timeout + 5 * config["execution"]["idle_wait_seconds"]
    overhead += config["telemetry"]["baseline_seconds"]
    workload["overhead_budget_seconds"] = overhead
    experiment["budget"].update(max_requests=5, max_wall_seconds=5 * (timeout + overhead))
    classify_workload_inputs(workload, config, bundle_dict, experiment_profile=PROFILE)
    return experiment


def freeze(loaded, destination=None):
    config = loaded.config.to_dict()
    require_review(loaded.bundle)
    experiment = experiment_for(config, loaded.bundle)
    workload = experiment["workloads"][0]
    config["bundle"]["path"] = "bundle.json"
    config_raw = json_bytes(config)
    bundle_raw = loaded.bundle.to_bytes()
    with TemporaryDirectory(prefix="inferyard-context-speed-") as temporary:
        root = Path(temporary)
        for kind, raw in (("config", config_raw), ("bundle", bundle_raw)):
            name = kind + ".json"
            (root / name).write_bytes(raw)
            workload[kind] = {"path": name, "sha256": hashlib.sha256(raw).hexdigest()}
        source = root / "preset.json"
        source.write_bytes(json_bytes(experiment))
        origin = loaded.source.parent.resolve() if loaded.source is not None else None
        if destination is None:
            return prepare_plan(source, source_directory=origin)[0]
        return write_plan(source, destination, source_directory=origin)
