"""Frozen declared lineage & conversion receipt replay (no provenance authentication)."""

import hashlib

from inferyard.contracts.json_digest import require_contract
from inferyard.contracts.schemas_lineage import CONVERSION as CONVERSION
from inferyard.contracts.schemas_lineage import LINEAGE as LINEAGE
from inferyard.contracts.schemas_lineage import QUANTIZATION as QUANTIZATION
from inferyard.contracts.schemas_lineage import RAW_RECORD as RAW_RECORD
from inferyard.contracts.schemas_lineage import RECORDS as RECORDS
from inferyard.contracts.schemas_lineage import REVISION as REVISION
from inferyard.contracts.validation import strict_json_loads, validate_value
from inferyard.errors import ContractError

_REC_PATH = "experiment.workloads.model_lineage_records"


def parse_record(raw, schema):
    require_contract(hashlib.sha256(raw["text"].encode("utf-8")).hexdigest() == raw["sha256"], _REC_PATH, "record bytes differ from hash")
    try:
        record = strict_json_loads(raw["text"])
    except (ValueError, RecursionError) as exc:
        raise ContractError(_REC_PATH, "invalid receipt JSON") from exc
    validate_value(record, schema, _REC_PATH)
    return record


def validate_records(workload):
    records = workload.get("model_lineage_records")
    if records is None:
        return
    lineage = workload.get("model_lineage")
    require_contract(lineage is not None, _REC_PATH, "receipts require lineage declaration")
    conv = parse_record(records["conversion"], CONVERSION)
    quant = parse_record(records["quantization"], QUANTIZATION)
    require_contract(all(conv[k] == lineage[k] for k in ("base_repo", "base_revision", "tokenizer_sha256")), _REC_PATH, "conversion source differs from declaration")
    arts = conv["base_artifacts"]
    require_contract(
        len({a["name"] for a in arts}) == len(arts)
        and sorted(arts, key=lambda a: a["name"]) == sorted(lineage["base_artifacts"], key=lambda a: a["name"]),
        _REC_PATH, "conversion artifacts differ from declaration",
    )
    for stage, rec in (("conversion", conv), ("quantization", quant)):
        require_contract(all(rec[f] == lineage[f"{stage}_{f}"] for f in ("tool_sha256", "recipe_sha256")), _REC_PATH, "tool or recipe differs from declaration")
    require_contract(quant["input_sha256"] == conv["output_sha256"], _REC_PATH, "conversion and quantization chain broken")
    require_contract(all(quant[f] == lineage[f] for f in ("output_sha256", "packing")), _REC_PATH, "quantized output differs from declaration")


def validate_lineage(workload, config):
    validate_records(workload)
    lineage = workload.get("model_lineage")
    if lineage is None:
        return
    model = config["model"]
    require_contract(
        lineage["packing"] == model["packing"] and ("sha256" not in model or lineage["output_sha256"] == model["sha256"]),
        "experiment.workloads.model_lineage", "output differs from config",
    )
    names = [a["name"] for a in lineage["base_artifacts"]]
    require_contract(len(names) == len(set(names)), "experiment.workloads.model_lineage", "duplicate base artifact name")
