"""Cross-record checks for memory diagnostics, including saved JSON."""

from inferyard.contracts.json_digest import check_contracts, require_contract
from inferyard.contracts.validation import validate_document


def windows_parent_verified(row, parent):
    return (
        parent is not None
        and row["start_identity"] is not None
        and row["parent_identity_missing_reason"] is None
        and parent["start_identity"] is not None
        and row["parent_start_identity"] == parent["start_identity"]
        and parent["start_identity"] <= row["start_identity"]
    )


def _reason_key(row):
    return (str(row["pid"]), row["code"])


def _reading(reading, path):
    require_contract(
        (reading["value"] is None) == (reading["missing_reason"] is not None),
        path, "missing value requires reason; observed value must not have reason",
    )


def _windows_process(row):
    _reading(row["private_commit"], "processes.private_commit")
    owner = row["ownership"]
    check_contracts((
        (row["decision"]["status"] != "review", "processes.decision", "executable identity does not prove application ownership"),
        (row["missing_reason"] is None or row["private_commit"]["value"] is None, "processes.private_commit", "failed identity must discard measurement"),
        ((owner["relation"] == "unknown") == (owner["missing_reason"] is not None), "processes.ownership", "unknown ownership requires reason"),
        (owner["relation"] == "unknown" or owner["session_id"] is not None, "processes.ownership", "known owner requires session"),
        (row["group_id"] is None or owner["relation"] != "unknown", "processes.group_id", "unknown ownership must not establish executable group"),
        (row["identity_source"] == "GetProcessTimes:creation_FILETIME_100ns_since_1601", "processes.identity_source", "wrong Windows identity source"),
    ))


def validate_memory_check(data):
    validate_document("memory_check", data)
    windows = data["kind"] == "memory_check.windows.v1"
    processes = {r["pid"]: r for r in data["processes"]}
    require_contract(len(processes) == len(data["processes"]), "processes", "duplicate PID")
    if windows:
        for row in processes.values():
            ident, parent = row["parent_start_identity"], processes.get(row["parent_pid"])
            check_contracts((
                (
                    ident is None
                    or (row["start_identity"] is not None and ident <= row["start_identity"] and (parent is None or parent["start_identity"] in (None, ident))),
                    "processes.parent_start_identity", "invalid parent identity",
                ),
                (
                    not row["parent_pid"] or row["missing_reason"] is not None or ident is not None or row["parent_identity_missing_reason"] is not None,
                    "processes.parent_identity_missing_reason", "unavailable parent identity requires reason",
                ),
            ))
    groups = {r["group_id"]: r for r in data["groups"]}
    requests = data["protected_requests"]
    check_contracts((
        (len(groups) == len(data["groups"]), "groups", "duplicate group"),
        (len({r["pid"] for r in requests}) == len(requests), "protected_requests", "duplicate PID"),
    ))
    for i, req in enumerate(requests):
        verified = req["status"] == "verified"
        require_contract(
            (req["start_identity"] is not None and req["reason"] is None) if verified else (req["start_identity"] is None and req["reason"] is not None),
            f"protected_requests[{i}]", "inconsistent protection identity",
        )
        if verified:
            row = processes.get(req["pid"])
            require_contract(
                row is not None and row["start_identity"] == req["start_identity"] and row["decision"]["status"] == "protected",
                f"protected_requests[{i}]", "protection not represented",
            )
    for reading in (data["memory_total"], data["memory_available"]):
        _reading(reading, "host_memory")
    cov = data["coverage"]
    missing = sum(
        r["missing_reason"] is not None or r.get("parent_identity_missing_reason") is not None
        or (windows and (r["ownership"]["missing_reason"] is not None or r["private_commit"]["missing_reason"] is not None))
        for r in processes.values()
    )
    complete = (
        not missing and not cov["unobserved"] and cov["truncation_reason"] is None
        and all(r["status"] == "verified" for r in requests)
        and data["memory_total"]["value"] is not None and data["memory_available"]["value"] is not None
    )
    check_contracts((
        (cov["observed"] == len(processes), "coverage.observed", "count mismatch"),
        (cov["missing"] == missing, "coverage.missing", "count mismatch"),
        (cov["total_pids"] == cov["observed"] + cov["unobserved"], "coverage.total_pids", "count mismatch"),
        (cov["complete"] == complete, "coverage.complete", "inconsistent completeness"),
    ))
    members = set()
    for gid, group in groups.items():
        pids = group["member_pids"]
        check_contracts((
            (len(set(pids)) == len(pids), "groups", "duplicate member"),
            (not members.intersection(pids), "groups", "member in multiple groups"),
            (all(pid in processes for pid in pids), "groups", "unknown member"),
        ))
        members.update(pids)
        rows = [processes[pid] for pid in pids]
        roots = sorted(
            r["pid"] for r in rows
            if r["parent_pid"] not in pids or (windows and not windows_parent_verified(r, processes.get(r["parent_pid"])))
        )
        rss_vals = [r["rss"]["value"] for r in rows]
        rss_known, rss_comp = sum(v for v in rss_vals if v is not None), all(v is not None for v in rss_vals)
        check_contracts((
            (all(r["group_id"] == gid for r in rows), "groups", "membership mismatch"),
            (group["root_pids"] == roots, "groups.root_pids", "root mismatch"),
            (group["rss_known_bytes"] == rss_known, "groups.rss_known_bytes", "sum mismatch"),
            (group["rss_complete"] == rss_comp, "groups.rss_complete", "inconsistent sum"),
            (group["rss_total_bytes"] == (rss_known if rss_comp else None), "groups.rss_total_bytes", "inconsistent total"),
        ))
        if windows:
            p_vals = [r["private_commit"]["value"] for r in rows]
            p_known, p_comp = sum(v for v in p_vals if v is not None), all(v is not None for v in p_vals)
            require_contract(
                group["private_commit_known_bytes"] == p_known
                and group["private_commit_complete"] == p_comp
                and group["private_commit_total_bytes"] == (p_known if p_comp else None),
                "groups.private_commit", "inconsistent total",
            )
        statuses = {r["decision"]["status"] for r in rows}
        expected = "protected" if "protected" in statuses else "unknown" if "unknown" in statuses else "review"
        exp_reasons = [reason for r in rows if r["decision"]["status"] == expected for reason in r["decision"]["reasons"]]
        check_contracts((
            (group["decision"]["status"] == expected, "groups.decision", "priority mismatch"),
            (
                sorted(group["decision"]["reasons"], key=_reason_key) == sorted(exp_reasons, key=_reason_key),
                "groups.decision.reasons", "reasons must represent member decisions",
            ),
        ))
    for row in processes.values():
        _reading(row["rss"], "processes.rss")
        if windows:
            _windows_process(row)
        p_miss = row.get("parent_identity_missing_reason")
        check_contracts((
            (row["start_identity"] is not None or row["missing_reason"] is not None, "processes.start_identity", "unavailable identity requires reason"),
            ((row["missing_reason"] is None) == (row["rss"]["value"] is not None), "processes.rss", "failed identity must discard measurement"),
            (row["parent_pid"] != 0 or row["parent_start_identity"] is None, "processes.parent_start_identity", "no parent must not have identity"),
            (all(r["pid"] == row["pid"] for r in row["decision"]["reasons"]), "processes.decision.reasons", "reason must reference this process"),
            (row["group_id"] is None or (row["group_id"] in groups and row["pid"] in members), "processes.group_id", "unknown group"),
            (p_miss is None or (row["parent_start_identity"] is None and row["start_identity"] is not None and row["missing_reason"] is None), "processes.parent_identity_missing_reason", "parent failure must not invalidate own identity or retain a parent edge"),
            ((row["missing_reason"] is None and p_miss is None) or row["decision"]["status"] != "review", "processes.decision", "missing checks"),
            (row["decision"]["status"] != "review" or (row["group_id"] is not None and row["start_identity"] is not None), "processes.decision", "review requires verified application identity"),
        ))
