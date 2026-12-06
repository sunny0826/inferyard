"""Cross-run environment checks for independently replayed ABBA evidence."""

from inferyard.analysis.environment import fields as identity_fields
from inferyard.errors import EvidenceError
from inferyard.evidence.engine_capabilities import observation_sealed
from inferyard.evidence.trial_evidence import TrialEvidence

LIMITATIONS = [
    "endpoint_agreement_does_not_prove_request_window_stationarity",
    "resource_off_arms_without_observations_remain_unqualified",
    "no_environment_eligibility_inherited_from_other_arms",
    "performance_comparison_requires_other_metric_and_protocol_gates",
]


def environment_record(root, data, *, require_boundary=False, reads=None):
    reads = TrialEvidence(root) if reads is None else reads
    if reads.manifest is None:
        raise EvidenceError("invalid_json_evidence")
    sealed = set(reads.manifest["files"])
    endpoints, evidence, reasons = [], [], []
    for stage in ("start", "end"):
        if not observation_sealed(reads, "environment", sealed, stage=stage):
            reasons.append(f"environment_endpoint_unsealed_or_missing:environment.{stage}.json")
            endpoints.append({})
        else:
            endpoints.append(reads.observation("environment", stage=stage))
            evidence.append(reads.observation_reference("environment", stage=stage))
    qual = data["summary"]["measurement_context"]["environment_qualification"]
    boundary_only = (
        observation_sealed(reads, "collector", sealed)
        and reads.observation("collector").get("collector") == "boundary-only.v1"
    )
    if boundary_only or require_boundary:
        from inferyard.analysis.boundary_environment import qualify_boundary_environment

        bracketed = qualify_boundary_environment(root, data, sealed, reads=reads)
        evidence.extend(bracketed["evidence_refs"])
        qual = (
            bracketed
            if boundary_only
            else {
                "definition": "periodic_and_outside_request_environment.v1",
                "eligible": qual["eligible"] and bracketed["eligible"],
                "reasons": sorted(set(qual["reasons"] + bracketed["reasons"])),
                "limitations": qual.get("limitations", []) + bracketed.get("limitations", []),
            }
        )
    return {
        "run_id": data["run"]["run_id"],
        "endpoints": endpoints,
        "evidence_refs": evidence,
        "endpoint_reasons": reasons,
        "qualification": qual,
    }


def assess_environments(arms, target):
    records = [*arms, target]
    reasons = {"four_arm_environments_required"} if len(arms) != 4 else set()
    fields = identity_fields([e for r in records for e in r["endpoints"]], include_policy=True)
    baseline, details = None, []
    for index, record in enumerate(records):
        label = "target" if index == len(arms) else f"arm_{index + 1}"
        local = set(record["endpoint_reasons"])
        for endpoint in record["endpoints"]:
            identity = {f: endpoint.get(f) for f in fields}
            local.update(f"environment_identity_unknown:{f}" for f, v in identity.items() if v is None)
            if baseline is None:
                baseline = identity
            else:
                local.update(
                    f"environment_identity_changed:{f}"
                    for f in fields
                    if identity[f] != baseline[f]
                )
        qual = record["qualification"]
        if not qual["eligible"]:
            local.update(("request_window_environment_not_qualified", *qual["reasons"]))
        reasons.update(f"{label}:{r}" for r in local)
        details.append(
            {
                "role": label,
                "run_id": record["run_id"],
                "eligible": not local,
                "reasons": sorted(local),
                "evidence_refs": record["evidence_refs"],
                "qualification_definition": qual.get("definition"),
                "limitations": qual.get("limitations", []),
            }
        )
    return {
        "definition": "abba_target_environment_qualification.v1",
        "eligible": not reasons,
        "reasons": sorted(reasons),
        "runs": details,
        "limitations": list(LIMITATIONS),
    }
