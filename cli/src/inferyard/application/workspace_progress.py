"""Discover onboarding artifacts; reuse authoritative offline evidence readers."""

from __future__ import annotations

import json
import re
import shlex
import tomllib
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.bundles.registry import (
    default_bundles, effective_metadata, is_context_speed_bundle, workspace_bundles,
)
from inferyard.config.community_workspace import (
    latest, latest_preflight, pending_workspace_bundle_bytes, preflight_files,
)
from inferyard.provisioning.preparation_io import PreparationError, read_json

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

_VALID_BUNDLE_NAME = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$")
_CANDIDATE_KINDS = frozenset({"config_candidate.v1", "local-engine-candidate.v1"})
_BINDING_KINDS = frozenset({"config_binding.v1", "local-engine-binding-output.v1"})


def command(*parts):
    return shlex.join(["inferyard", *(str(part) for part in parts)])


def new_output(root, stem):
    number = 1
    while (root / f"{stem}-{number}").exists() or (root / f"{stem}-{number}").is_symlink():
        number += 1
    return root / f"{stem}-{number}"


def preparation(path, kind):
    value = read_json(path)
    allowed = (kind,) if isinstance(kind, str) else kind
    if type(value) is not dict or value.get("kind") not in allowed or value.get("schema_version") != 3:
        raise PreparationError("workspace_artifact_unreadable")
    return value


def _required_path(record, key):
    value = record.get(key)
    if not isinstance(value, str) or not value:
        raise PreparationError("workspace_artifact_unreadable")
    return Path(value)


def artifact_paths(root, marker):
    if not root.exists():
        return []
    if not root.is_dir():
        raise PreparationError("workspace_artifact_unreadable")
    return [path / marker for path in root.iterdir() if path.is_dir() and (path / marker).exists()]


def _load_prep_records(root, kinds, required_keys, readable_key):
    records = []
    for path in artifact_paths(root, "preparation.json"):
        record = preparation(path, kinds)
        for key in required_keys:
            _required_path(record, key)
        _required_path(record, readable_key).read_bytes()
        records.append((path.parent, record))
    return records


def candidates(workspace):
    return _load_prep_records(workspace / "candidates", _CANDIDATE_KINDS, ("bundle",), "candidate")


def bindings(workspace):
    return _load_prep_records(workspace / "bound", _BINDING_KINDS, ("candidate",), "config")


def run_records(workspace, results_root=None):
    from inferyard.analysis.ledger import read_trial
    from inferyard.errors import EvidenceError

    root = results_root if results_root is not None else workspace / "results"
    if not root.exists():
        return []
    if not root.is_dir():
        raise PreparationError("workspace_artifact_unreadable")
    paths = []
    for child in root.iterdir():
        if not child.is_dir():
            continue
        if (child / "runs").is_dir():
            if (child / "batch.json").exists():
                read_json(child / "batch.json")
            paths.extend(p for p in (child / "runs").iterdir() if p.is_dir())
        elif (child / "inputs.json").exists() or (child / "run.json").exists():
            paths.append(child)
    records = []
    for path in sorted(paths):
        metadata = {}
        try:
            data = read_trial(path, metadata=metadata)
            sealed = metadata["manifest"] is not None
        except EvidenceError:
            if (path / "manifest.json").exists():
                raise
            from inferyard.analysis.run_projection import read_unsealed_trial

            data, sealed = read_unsealed_trial(path), False
        records.append((
            path,
            data,
            {"path": str(path.resolve()), "complete": data["summary"]["completeness"] == "complete", "sealed": sealed},
        ))
    return records


def report_state(workspace, completed, reports_root=None):
    from inferyard.evidence.storage import resolve_source
    from inferyard.reporting.studio_report import read_studio_report

    root = reports_root if reports_root is not None else workspace / "reports"
    matching = []
    for marker in artifact_paths(root, "studio.json"):
        saved = read_studio_report(marker.parent)
        paths = [str(resolve_source(marker.parent, run["source"]["path"])) for run in saved["runs"]]
        if completed and set(completed).issubset(paths):
            matching.append((marker.parent, paths))
    if not matching:
        return {"status": "missing", "path": None, "runs": []}
    path = latest([p for p, _ in matching])
    return {"status": "present", "path": str(path), "runs": next(ps for c, ps in matching if c == path)}


def run_groups(matching):
    """Group a bundle's runs by frozen plan, newest group last (run ids sort by time)."""
    groups: dict[str, list] = {}
    for entry in matching:
        groups.setdefault(entry[1]["run"]["plan_sha256"], []).append(entry)
    return sorted(groups.values(), key=lambda group: group[-1][0].name)


def group_complete(group):
    """Reuse the authoritative plan history projection, not a per-run shortcut."""
    from inferyard.analysis.ledger import plan_progress

    progress = plan_progress(group[0][1]["plan"], [data for _, data, _ in group])
    return all(trial["status"] == "complete" for trial in progress)


def unfinished_attempt(group):
    """Latest attempt of the first incomplete trial, mirroring the batch runner's choice."""
    by_trial: dict[str, list] = {}
    for path, data, _ in group:
        by_trial.setdefault(data["run"]["trial_id"], []).append((path, data))
    for trial in group[0][1]["plan"]["trials"]:
        attempts = by_trial.get(trial["trial_id"], ())
        if not attempts:
            return None
        path, data = attempts[-1]
        if data["summary"]["completeness"] != "complete":
            return path, data
    return None


def resume_command(path, data, bound):
    """resume for saved unexecuted cases; otherwise restart via the plan or the bound config."""
    batch = path.parent.parent
    if data["run"]["execution_mode"] == "single":
        return "run", command("run", "--config", bound["config"]), "single_run_resume_not_supported"
    batch_cmd = command("run", "--plan", batch / "frozen-plan" / "plan.json", "--output-root", batch)
    if any(w["protocol"]["kind"] == "duration" for w in data["plan"]["experiment"]["workloads"]):
        return "run", batch_cmd, "duration_resume_requires_new_window"
    if any(r["execution_state"] == "not_executed" for r in data["requests"]):
        return "resume", command("resume", "--from-run", path), None
    return "run", batch_cmd, "batch_plan_not_finished"


def _path_in_workspace(workspace, raw):
    if not isinstance(raw, str) or not raw or not (candidate := Path(raw)).is_absolute():
        return False
    try:
        return candidate.resolve().is_relative_to(workspace)
    except OSError:
        return False


def plan_belongs_to_workspace(workspace, plan):
    bindings = plan.get("runtime_bindings") if isinstance(plan, dict) else None
    return isinstance(bindings, list) and any(
        isinstance(item, dict) and _path_in_workspace(workspace, item.get("source_directory"))
        for item in bindings
    )


def run_belongs_to_workspace(workspace, bundle_path, data):
    if plan_belongs_to_workspace(workspace, data.get("plan")):
        return True
    config = data.get("config")
    bundle_cfg = config.get("bundle") if isinstance(config, dict) else None
    raw = bundle_cfg.get("path") if isinstance(bundle_cfg, dict) else None
    if isinstance(raw, str) and raw and Path(raw).is_absolute():
        try:
            resolved = Path(raw).resolve()
            return resolved == bundle_path or resolved.is_relative_to(workspace)
        except OSError:
            return False
    return False


def _candidate_version_matches(record: JSONRecord, expected_version: str) -> bool:
    try:
        parsed = tomllib.loads(Path(str(record["candidate"])).read_text(encoding="utf-8"))
    except (OSError, UnicodeError, tomllib.TOMLDecodeError):
        return True
    declared = parsed.get("bundle")
    declared_version = declared.get("version") if isinstance(declared, dict) else None
    return not isinstance(declared_version, str) or declared_version == expected_version


def _effective_bundle_version(workspace: Path, name: str, bundle_path: Path) -> str | None:
    pending = pending_workspace_bundle_bytes(workspace, name)
    bundle = json.loads(pending.decode("utf-8")) if pending is not None else read_json(bundle_path)
    version = bundle.get("version") if type(bundle) is dict else None
    return version if isinstance(version, str) else None


def _matching_bundle_candidates(
    candidate_records: list[tuple[Path, JSONRecord]],
    workspace: Path,
    name: str,
    bundle_path: Path,
) -> list[tuple[Path, JSONRecord]]:
    expected_version = _effective_bundle_version(workspace, name, bundle_path)
    if expected_version is None:
        return candidate_records
    return [
        (path, record)
        for path, record in candidate_records
        if Path(str(record["bundle"])).resolve() != bundle_path
        or _candidate_version_matches(record, expected_version)
    ]


def bundle_state(
    workspace, name, bundle_path, preflight, candidate_records, bound_records, runs, results_root=None
):
    bundle = read_json(bundle_path)
    candidate_paths = {p: r for p, r in candidate_records if Path(r["bundle"]).resolve() == bundle_path}
    candidate_path = latest(candidate_paths)
    candidate = candidate_paths.get(candidate_path)
    bound_paths = {
        p: r for p, r in bound_records
        if candidate and Path(r["candidate"]).resolve() == Path(candidate["candidate"]).resolve()
    }
    bound_path = latest(bound_paths)
    bound = bound_paths.get(bound_path)
    external_results = results_root is not None and results_root != workspace / "results"
    matching = [
        (p, d, s) for p, d, s in runs
        if d["bundle"] == bundle and not d["run"]["diagnostic"]
        and (not external_results or run_belongs_to_workspace(workspace, bundle_path, d))
    ]
    report_runs = None
    result = {
        "bundle": name, "phase": "preflight_missing",
        "candidate_path": str(candidate_path) if candidate_path else None,
        "bound_path": str(bound_path) if bound_path else None, "runs": [s for _, _, s in matching],
        "next_action": "device_check", "next_command": None, "blocked_reason": None,
    }
    if preflight is None:
        result["next_command"] = device_command(workspace)
    elif candidate is None:
        result.update(phase="candidate_missing", next_action="prepare_candidate")
        report = read_json(preflight)
        system = report["hardware"]["platform"]
        option, variable = (
            ("--runtime-receipt", "INFERYARD_RUNTIME_RECEIPT")
            if system == "Windows"
            else ("--engine", "INFERYARD_ENGINE")
        )
        create_parts = ["config", "create", "--workspace", workspace, "--bundle", name]
        if external_results:
            create_parts.extend(["--results", results_root])
        result["next_command"] = (
            command(*create_parts)
            + f' {option} "${{{variable}:?Set {variable} to the existing local asset}}" '
            + shlex.join(["--out", str(new_output(workspace / "candidates", name))])
        )
        recommendation = report.get("recommendation", {})
        if recommendation.get("status") != "recommended":
            result["blocked_reason"] = recommendation.get("reason") or "device_preflight_blocked"
        if system not in ("Darwin", "Windows"):
            result["blocked_reason"] = "unsupported_platform"
    elif bound is None:
        result.update(
            phase="bound_missing",
            next_action="bind",
            next_command=(
                command("config", "bind", "--candidate", candidate["candidate"])
                + ' --pid "${INFERYARD_SERVER_PID:?Set the externally started service PID}"'
                + ' --endpoint "${INFERYARD_ENDPOINT:?Set the local service endpoint}" '
                + shlex.join(["--out", str(new_output(workspace / "bound", name))])
            ),
        )
    elif not matching:
        result.update(phase="run_missing", next_action="run", next_command=command("run", "--config", bound["config"]))
    else:
        groups = run_groups(matching)
        if group_complete(groups[-1]):
            result.update(phase="run_complete", next_action="none")
            report_runs = [s["path"] for _, _, s in groups[-1] if s["complete"]]
        else:
            attempt = unfinished_attempt(groups[-1]) or groups[-1][-1][:2]
            action, text, blocked = resume_command(attempt[0], attempt[1], bound)
            result.update(phase="run_incomplete", next_action=action, next_command=text)
            if blocked:
                result["blocked_reason"] = blocked
    meta = effective_metadata(bundle, name) if type(bundle) is dict else {}
    for field in ("display_name", "description"):
        if meta.get(field) is not None:
            result[field] = meta[field]
    if is_context_speed_bundle(bundle, name):
        return _update_context_speed(workspace, result, bundle, bound, results_root=results_root)
    return result, report_runs


def device_command(workspace):
    return command("device-check", "--json", "--out", new_output(workspace / "preflight", "device"))


def _validate_workspace_preflights(workspace: Path) -> None:
    for preflight in preflight_files(workspace):
        report = read_json(preflight)
        bad = (
            type(report) is not dict
            or report.get("kind") != "device_preflight.v1"
            or type(report.get("hardware")) is not dict
            or type(report.get("recommendation")) is not dict
        )
        if bad:
            raise PreparationError("workspace_artifact_unreadable")


def _initialized_bundle_names(initialized: JSONRecord) -> list[str]:
    names = initialized.get("bundles")
    if type(names) is not list or not names:
        raise PreparationError("workspace_artifact_unreadable")
    parsed: list[str] = []
    for item in names:
        if type(item) is not dict:
            raise PreparationError("workspace_artifact_unreadable")
        bundle_name = item.get("bundle")
        if type(bundle_name) is not str or not _VALID_BUNDLE_NAME.fullmatch(bundle_name):
            raise PreparationError("workspace_artifact_unreadable")
        parsed.append(bundle_name)
    if len(set(parsed)) != len(parsed):
        raise PreparationError("workspace_artifact_unreadable")
    return parsed


def _scope_bundle_names(initialized: JSONRecord, bundle_names: list[str]) -> set[str]:
    if "default_bundles" in initialized:
        raw = initialized["default_bundles"]
        if type(raw) is not list or not raw:
            raise PreparationError("workspace_artifact_unreadable")
        parsed: set[str] = set()
        for name in raw:
            if type(name) is not str or name not in bundle_names or name in parsed:
                raise PreparationError("workspace_artifact_unreadable")
            parsed.add(name)
        return parsed
    if tuple(bundle_names) == workspace_bundles():
        return set(default_bundles())
    return set(bundle_names)


def _next_workspace_action(
    scope_bundles: list[JSONRecord], report: JSONRecord, completed: list[str], reports: Path
) -> tuple[str, str | None]:
    pending = next((b for b in scope_bundles if b["next_action"] != "none"), None)
    if pending:
        action = "run" if pending["next_action"] == "resume" else str(pending["next_action"])
        next_cmd = pending["next_command"]
        return action, next_cmd if isinstance(next_cmd, str) else None
    if report["status"] == "missing":
        return "report", command("report", "--runs", *completed, "--out", new_output(reports, "summary"))
    return "done", None


def _completed_scope_sources(
    scope_bundles: list[JSONRecord], scope_sources: list[str]
) -> list[str]:
    return scope_sources if all(b["phase"] == "run_complete" for b in scope_bundles) else []


def inspect_workspace(
    path: Path, *, results_root: Path | None = None, reports_root: Path | None = None
) -> JSONRecord:
    workspace = path.resolve(strict=True)
    results = results_root.resolve() if results_root is not None else workspace / "results"
    reports = reports_root.resolve() if reports_root is not None else workspace / "reports"
    initialized = preparation(workspace / "preparation.json", "community_init.v1")
    _validate_workspace_preflights(workspace)
    preflight = latest_preflight(workspace)
    candidate_records, bound_records, runs = candidates(workspace), bindings(workspace), run_records(workspace, results)
    bundle_names = _initialized_bundle_names(initialized)
    scope_names = _scope_bundle_names(initialized, bundle_names)
    bundles, scope_sources = [], []
    for name in bundle_names:
        bundle_path = (workspace / "bundles" / (name + ".json")).resolve(strict=True)
        matched_candidates = _matching_bundle_candidates(candidate_records, workspace, name, bundle_path)
        state, report_runs = bundle_state(
            workspace, name, bundle_path, preflight, matched_candidates, bound_records, runs, results
        )
        bundles.append(state)
        if report_runs and name in scope_names:
            scope_sources.extend(report_runs)
    scope_bundles = [b for b in bundles if b["bundle"] in scope_names]
    completed = _completed_scope_sources(scope_bundles, scope_sources)
    report = report_state(workspace, completed, reports)
    action, next_command = _next_workspace_action(scope_bundles, report, completed, reports)
    return {
        "kind": "progress",
        "progress_version": 2,
        "workspace": str(workspace),
        "device_preflight": {"status": "ok" if preflight else "missing", "path": str(preflight) if preflight else None},
        "bundles": bundles,
        "report": report,
        "next_action": action,
        "next_command": next_command,
        "default_scope_complete": bool(scope_bundles) and action == "done",
    }


def _update_context_speed(workspace, result, bundle, bound, *, results_root=None):
    from inferyard.application.context_speed import read_inputs
    from inferyard.config.context_speed_profile import classify_verified_inputs
    from inferyard.config.plan_inputs import read_frozen_plan
    from inferyard.contracts.json_digest import validate_batch_envelope
    from inferyard.evidence.storage import read_json

    batches, results = [], (results_root if results_root is not None else workspace / "results")
    external_results = results_root is not None and results_root != workspace / "results"
    if results.is_dir():
        for path in results.iterdir():
            if not path.is_dir() or not (path / "batch.json").exists():
                continue
            plan, loaded = read_frozen_plan(path / "frozen-plan/plan.json")
            if external_results and not plan_belongs_to_workspace(workspace, plan):
                continue
            if not any(classify_verified_inputs(plan, i.config.to_dict(), i.bundle.to_dict()) for i in loaded.values()):
                continue
            runs_dir = path / "runs"
            if runs_dir.is_dir() and any(
                r.is_dir() and ((r / "inputs.json").exists() or (r / "run.json").exists()) and not (r / "manifest.json").exists()
                for r in runs_dir.iterdir()
            ):
                validate_batch_envelope(read_json(path / "batch.json"), plan["plan_sha256"])
                continue
            _, loaded, _ = read_inputs(path)
            if any(i.bundle.to_dict() == bundle for i in loaded.values()):
                batches.append(path)
    if (batch := latest(batches)) is not None:
        result.update(phase="results_available", next_action="speed_results", next_command=command("speed-results", "--batch", batch), blocked_reason=None)
    elif bound:
        plans = []
        if results.is_dir():
            for path in results.iterdir():
                if not path.is_dir() or not (path / "plan.json").exists():
                    continue
                plan, loaded = read_frozen_plan(path / "plan.json")
                if external_results and not plan_belongs_to_workspace(workspace, plan):
                    continue
                if all(classify_verified_inputs(plan, i.config.to_dict(), i.bundle.to_dict()) and i.bundle.to_dict() == bundle for i in loaded.values()):
                    plans.append(path / "plan.json")
        if (frozen := latest(plans)):
            result.update(phase="run_missing", next_action="run", blocked_reason=None, next_command=command("run", "--plan", frozen, "--output-root", new_output(results, "speed-batch")))
            return result, None
        result.update(phase="plan_missing", next_action="freeze_plan", blocked_reason=None, next_command=command("plan", "--preset", "context-speed", "--config", bound["config"], "--out", new_output(results, "speed-plan")))
    elif result["next_action"] == "prepare_candidate":
        result["next_command"] += ' --profile context-speed --context-size "${INFERYARD_CONTEXT_SIZE:?Choose 65536, 131072 or 262144}"'
    return result, None
