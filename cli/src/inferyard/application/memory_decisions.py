"""Conservative process grouping and protection decisions for macOS and Windows."""

import hashlib
from pathlib import PurePosixPath, PureWindowsPath

PROTECTED_APPS = frozenset({
    "lody", "cursor", "visual studio code", "terminal", "iterm", "iterm2", "warp", "lm studio",
    "raycast", "clash verge", "uuremote", "rustdesk", "anydesk", "teamviewer", "magpie", "kimi",
    "kimicu", "grok bot",
})
PROTECTED_BINARIES = frozenset({"codex", "claude", "lody", "llama-server", "ollama", "sshd", "ssh", "mosh"})
WINDOWS_PROTECTED_NAMES = frozenset({
    "system", "registry", "secure system", "memory compression", "smss.exe", "csrss.exe",
    "wininit.exe", "winlogon.exe", "services.exe", "svchost.exe", "lsass.exe", "lsaiso.exe",
    "msmpeng.exe", "nissrv.exe", "mssense.exe", "securityhealthservice.exe",
    "securityhealthsystray.exe", "sgrmbroker.exe", "senseir.exe", "sensece.exe", "codex.exe",
    "claude.exe", "lody.exe", "cursor.exe", "code.exe", "dimagent.exe", "kimi.exe", "kimicu.exe",
    "grokbot.exe", "llama-server.exe", "ollama.exe", "lm studio.exe", "ssh.exe", "sshd.exe",
    "mosh.exe", "powershell.exe", "pwsh.exe", "cmd.exe", "windowsterminal.exe", "conhost.exe",
    "openconsole.exe", "rustdesk.exe", "anydesk.exe", "teamviewer.exe", "uuremote.exe",
})
_WINDOWS_PROTECTED_PARTS = frozenset(
    {".lody", ".codex", ".claude", "windows defender", "windows defender advanced threat protection"}
)
_MACOS_SYSTEM_PREFIXES = ("/System/", "/usr/bin/", "/usr/sbin/", "/usr/libexec/", "/sbin/", "/bin/")


def decision(status, code, pid=None):
    return {"status": status, "reasons": [{"code": code, "pid": pid}]}


def _ancestors(pid, rows, *, require_monotonic=False):
    seen = set()
    while pid in rows and pid not in seen:
        seen.add(pid)
        row = rows[pid]
        parent = rows.get(row["parent_pid"])
        if (
            parent is None
            or row.get("parent_identity_missing_reason") is not None
            or row["start_identity"] is None
            or parent["start_identity"] is None
            or row["parent_start_identity"] != parent["start_identity"]
            or (require_monotonic and parent["start_identity"] > row["start_identity"])
        ):
            break
        pid = parent["pid"]
    return seen


def _verify_protect_pids(rows, protect_pids, protected, *, require_no_missing=False):
    requests = []
    for pid in sorted(set(protect_pids)):
        row = rows.get(pid)
        verified = (
            row is not None
            and row["start_identity"] is not None
            and (not require_no_missing or not row["missing_reason"])
        )
        requests.append({
            "pid": pid,
            "start_identity": row["start_identity"] if verified else None,
            "status": "verified" if verified else "unavailable",
            "reason": None if verified else "protection_identity_unavailable",
        })
        if verified:
            protected[pid] = "declared_protection"
    return requests


def _propagate_descendants(rows, protected, excluded, *, require_monotonic=False, snapshot_roots=False):
    source = protected.copy() if snapshot_roots else protected
    for pid in rows:
        ancestors = _ancestors(pid, rows, require_monotonic=require_monotonic) - {pid}
        if any(source.get(p) not in excluded for p in ancestors):
            protected.setdefault(pid, "protected_descendant")


def _public_process(pid, row, identity_source, display_name, gid, selected, **extra):
    name = "".join(c for c in display_name if c.isprintable())[:128] or "unavailable"
    return {
        "pid": pid,
        "start_identity": row["start_identity"],
        "identity_source": identity_source,
        "parent_pid": row["parent_pid"],
        "parent_start_identity": row["parent_start_identity"],
        "parent_identity_missing_reason": row.get("parent_identity_missing_reason"),
        "display_name": name,
        "rss": row["rss"],
        **extra,
        "missing_reason": row["missing_reason"],
        "group_id": gid,
        "decision": selected,
    }


def _group_id(prefix, key):
    return f"{prefix}-" + hashlib.sha256(key.encode()).hexdigest()[:24]


def _metric_summary(members, field):
    values = [m[field]["value"] for m in members]
    known = sum(v for v in values if v is not None)
    complete = all(v is not None for v in values)
    return {
        f"{field}_known_bytes": known,
        f"{field}_total_bytes": known if complete else None,
        f"{field}_complete": complete,
    }


def _group_decision(members, *, allow_review=False):
    states = {m["decision"]["status"] for m in members}
    status = (
        "protected" if "protected" in states
        else "unknown" if "unknown" in states or not allow_review
        else "review"
    )
    reasons = [r for m in members if m["decision"]["status"] == status for r in m["decision"]["reasons"]]
    return {"status": status, "reasons": reasons}


def _macos_protected_reason(row, uid):
    if row["pid"] == 0:
        return "system_process"
    if row["uid"] is not None and row["uid"] != uid:
        return "other_account"
    if executable := row["executable"]:
        path = PurePosixPath(executable)
        if str(path).startswith(_MACOS_SYSTEM_PREFIXES):
            return "system_process"
        if ".lody" in path.parts or path.name.lower() in PROTECTED_BINARIES:
            return "agent_or_service"
    if (bundle := row["bundle"]) and bundle["name"].lower() in PROTECTED_APPS:
        return "agent_service_or_connection_application"
    return None


def project(snapshot, protect_pids, uid):
    from inferyard.platforms.memory_macos import IDENTITY_SOURCE

    rows = {row["pid"]: row for row in snapshot["rows"]}
    protected = {pid: "collector_or_caller_ancestor" for pid in _ancestors(snapshot["caller_pid"], rows)}
    requests = _verify_protect_pids(rows, protect_pids, protected, require_no_missing=True)
    for pid, row in rows.items():
        if reason := _macos_protected_reason(row, uid):
            protected.setdefault(pid, reason)
    _propagate_descendants(
        rows, protected, (None, "collector_or_caller_ancestor", "system_process", "other_account")
    )
    incomplete_classification = (
        snapshot["truncation_reason"] is not None
        or any(r["status"] != "verified" for r in requests)
        or any(
            row["missing_reason"] not in (None, "process_exited")
            and row["uid"] in (None, uid)
            and row["pid"] not in protected
            for row in rows.values()
        )
    )
    assignments = {pid: row["bundle"] for pid, row in rows.items() if row["bundle"]}
    sources = dict.fromkeys(assignments, "verified_bundle")
    native_bundles = assignments.copy()
    for pid, row in rows.items():
        parents = _ancestors(pid, rows) - {pid}
        bundles = {native_bundles[p]["key"]: native_bundles[p] for p in parents if p in native_bundles}
        own = assignments.get(pid)
        if len(bundles) > 1 or (own and bundles and own["key"] not in bundles):
            assignments.pop(pid, None)
            sources.pop(pid, None)
        elif not own and len(bundles) == 1 and row["missing_reason"] is None:
            assignments[pid] = next(iter(bundles.values()))
            sources[pid] = "verified_bundle_and_parent"
    processes, groups = [], {}
    for pid, row in rows.items():
        bundle = assignments.get(pid)
        gid = _group_id("app", bundle["key"]) if bundle else None
        if pid in protected:
            selected = decision("protected", protected[pid], pid)
        elif row["missing_reason"] or row.get("parent_identity_missing_reason") or incomplete_classification:
            selected = decision(
                "unknown",
                row["missing_reason"] or row.get("parent_identity_missing_reason") or "incomplete_protection_checks",
                pid,
            )
        elif bundle and row["uid"] == uid:
            selected = decision("review", "verified_application_requires_user_review", pid)
        else:
            selected = decision("unknown", "application_or_dependency_unverified", pid)
        public = _public_process(pid, row, IDENTITY_SOURCE, bundle["name"] if bundle else row["name"], gid, selected)
        processes.append(public)
        if gid:
            groups.setdefault(gid, {"group_id": gid, "display_name": public["display_name"], "members": []})["members"].append(public)
    output_groups = [
        {
            "group_id": g["group_id"],
            "display_name": g["display_name"],
            "member_pids": sorted(pids := {m["pid"] for m in g["members"]}),
            "root_pids": sorted(m["pid"] for m in g["members"] if m["parent_pid"] not in pids),
            "grouping_source": "verified_bundle_and_parent"
            if any(sources[p] != "verified_bundle" for p in pids)
            else "verified_bundle",
            **_metric_summary(g["members"], "rss"),
            "decision": _group_decision(g["members"], allow_review=True),
        }
        for g in groups.values()
    ]
    return sorted(processes, key=lambda p: p["pid"]), sorted(output_groups, key=lambda g: -g["rss_known_bytes"]), requests


def _windows_protected_reason(row, snapshot):
    if row["pid"] in (0, 4):
        return "system_process"
    if row["session"] == 0:
        return "service_session"
    if row["owner"] is not None and snapshot["caller_owner"] is not None:
        if row["owner"] != snapshot["caller_owner"]:
            return "other_account"
        if row["session"] != snapshot["caller_session"]:
            return "other_session"
    path = PureWindowsPath(row["executable"] or "")
    if (
        row["name"].casefold() in WINDOWS_PROTECTED_NAMES
        or path.name.casefold() in WINDOWS_PROTECTED_NAMES
        or any(part.casefold() in _WINDOWS_PROTECTED_PARTS for part in path.parts)
    ):
        return "agent_security_service_or_connection"
    root = snapshot.get("system_root")
    return "system_process" if root and path.is_relative_to(PureWindowsPath(root)) else None


def windows_missing(row):
    return bool(
        row["missing_reason"]
        or row.get("parent_identity_missing_reason")
        or row["ownership"]["missing_reason"]
        or row["private_commit"]["missing_reason"]
    )


def project_windows(snapshot, protect_pids):
    from inferyard.contracts.memory_check import windows_parent_verified
    from inferyard.platforms.memory_windows import IDENTITY_SOURCE

    rows = {row["pid"]: row.copy() for row in snapshot["rows"]}
    for row in rows.values():
        parent = rows.get(row["parent_pid"])
        if (
            row["parent_start_identity"] is not None
            and parent is not None
            and parent["start_identity"] is not None
            and row["parent_start_identity"] != parent["start_identity"]
        ):
            row["parent_start_identity"] = None
            row["parent_identity_missing_reason"] = "parent_identity_changed"
    protected = {
        pid: "collector_or_caller_ancestor"
        for caller in (snapshot["caller_pid"], snapshot["collector_pid"])
        for pid in _ancestors(caller, rows, require_monotonic=True)
    }
    requests = _verify_protect_pids(rows, protect_pids, protected)
    for pid, row in rows.items():
        if reason := _windows_protected_reason(row, snapshot):
            if protected.get(pid) == "collector_or_caller_ancestor" and reason != "system_process":
                protected[pid] = reason
            else:
                protected.setdefault(pid, reason)
    _propagate_descendants(
        rows, protected, (None, "collector_or_caller_ancestor", "system_process"),
        require_monotonic=True, snapshot_roots=True,
    )
    processes, grouped = [], {}
    for pid, row in rows.items():
        relation, owner_reason = "unknown", row["ownership_missing_reason"]
        if row["owner"] is not None and snapshot["caller_owner"] is not None:
            relation = "same_account" if row["owner"] == snapshot["caller_owner"] else "other_account"
        else:
            owner_reason = owner_reason or "caller_ownership_unavailable"
        image = row["image"]
        key = f"{image['key']}:{row['owner']}:{row['session']}" if image and relation != "unknown" and not owner_reason else None
        gid = _group_id("exe", key) if key else None
        code = (
            protected.get(pid)
            or row["missing_reason"]
            or owner_reason
            or (row["parent_identity_missing_reason"] or "application_ownership_unverified")
        )
        public = _public_process(
            pid, row, IDENTITY_SOURCE, row["name"], gid,
            decision("protected" if pid in protected else "unknown", code, pid),
            private_commit=row["private_commit"],
            ownership={"relation": relation, "session_id": row["session"], "missing_reason": owner_reason},
        )
        processes.append(public)
        if gid:
            grouped.setdefault(gid, []).append(public)
    groups = [
        {
            "group_id": gid,
            "display_name": members[0]["display_name"],
            "member_pids": sorted(pids := {m["pid"] for m in members}),
            "root_pids": sorted(
                m["pid"] for m in members
                if m["parent_pid"] not in pids or not windows_parent_verified(m, rows.get(m["parent_pid"]))
            ),
            "grouping_source": "verified_executable_owner_session",
            "decision": _group_decision(members),
            **_metric_summary(members, "rss"),
            **_metric_summary(members, "private_commit"),
        }
        for gid, members in grouped.items()
    ]
    return sorted(processes, key=lambda p: p["pid"]), sorted(groups, key=lambda g: -g["rss_known_bytes"]), requests
