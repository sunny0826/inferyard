"""Application handlers for `inferyard catalog *` subcommands."""

from __future__ import annotations

import json
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.application.preparation import _run_prepared
from inferyard.application.types import CommandRequest, CommandResult
from inferyard.catalog.curation import (
    CatalogAddOptions,
    MatrixPlanOptions,
    add_catalog_entry,
    import_evidence,
    list_pending,
    plan_pending_matrix,
)
from inferyard.catalog.fit import recommend_catalog
from inferyard.catalog.loader import (
    default_models_dir,
    load_catalog,
    refresh_catalog,
    validate_catalog,
)
from inferyard.errors import ContractError

if TYPE_CHECKING:
    from collections.abc import Callable

    from inferyard.contracts.json_digest import JSONRecord

    type _CommandHandler = Callable[[CommandRequest], tuple[int, CommandResult]]


def _load_hardware(request: CommandRequest) -> JSONRecord:
    hw_path: Path | None = request.catalog_hardware_json
    if hw_path is not None:
        doc = json.loads(hw_path.read_text(encoding="utf-8"))
        if isinstance(doc, dict) and isinstance(doc.get("hardware"), dict):
            return doc["hardware"]
        if isinstance(doc, dict) and isinstance(doc.get("details"), dict) and isinstance(doc["details"].get("hardware"), dict):
            return doc["details"]["hardware"]
        if isinstance(doc, dict):
            return doc
        raise ContractError("hardware_json", "expected a JSON object")
    from inferyard.platforms.device_preflight import hardware_snapshot

    return hardware_snapshot(Path.cwd())


def _load_assets(request: CommandRequest) -> JSONRecord | None:
    assets_path: Path | None = request.catalog_assets_json
    if assets_path is None:
        return None
    doc = json.loads(assets_path.read_text(encoding="utf-8"))
    if isinstance(doc, dict) and isinstance(doc.get("details"), dict):
        return doc["details"]
    return doc if isinstance(doc, dict) else None


def _load_evidence_map(ev_dir: Path) -> dict[str, list[JSONRecord]]:
    ev_map: dict[str, list[JSONRecord]] = {}
    if not ev_dir.is_dir():
        return ev_map
    for path in sorted(ev_dir.glob("*.json")):
        doc = json.loads(path.read_text(encoding="utf-8"))
        aid = str(doc.get("artifact_id") or "") if isinstance(doc, dict) else ""
        if aid and isinstance(doc.get("entries"), list):
            ev_map[aid] = [entry for entry in doc["entries"] if isinstance(entry, dict)]
    return ev_map


def _handle_verify(request: CommandRequest) -> tuple[int, CommandResult]:
    target = request.catalog_models_dir or default_models_dir()
    cat = load_catalog(models_dir=target, use_cache=False)
    ev_map = _load_evidence_map(target / "evidence")
    errors = validate_catalog(cat, evidence_map=ev_map)
    raw_models = cat.get("models")
    details: JSONRecord = {
        "models_dir": str(target),
        "family_count": len(raw_models) if isinstance(raw_models, list) else 0,
        "evidence_count": len(ev_map),
        "errors": errors,
    }
    if errors:
        return 2, CommandResult(request.command, "invalid", "incomplete", limitations=("catalog_invalid",), details=details)
    return 0, CommandResult(request.command, "verified", "complete", details=details)


def _handle_recommend(request: CommandRequest, *, status: str) -> tuple[int, CommandResult]:
    cat = load_catalog(models_dir=request.catalog_models_dir)
    hw = _load_hardware(request)
    snap = recommend_catalog(
        cat,
        hw,
        intent=request.catalog_intent or "all",
        curation=request.catalog_curation or "all",
        engine=request.catalog_engine or "all",
        only_compatible=request.catalog_only_compatible,
    )
    return 0, CommandResult(request.command, status, "complete", details=snap)


def _handle_list(request: CommandRequest) -> tuple[int, CommandResult]:
    return _handle_recommend(request, status="listed")


def _handle_recommend_cmd(request: CommandRequest) -> tuple[int, CommandResult]:
    return _handle_recommend(request, status="recommended")


def _handle_refresh(request: CommandRequest) -> tuple[int, CommandResult]:
    if not request.catalog_url:
        raise ContractError("url", "refresh requires --url")
    result = refresh_catalog(
        request.catalog_url,
        proxy_origin=request.proxy_origin,
        expected_sha256=request.expected_sha256,
    )
    status = str(result.get("status") or "error")
    code = 0 if status in ("updated", "not_modified", "offline_fallback") else 2
    return code, CommandResult(request.command, status, "complete" if code == 0 else "incomplete", details=result)


def _handle_pending(request: CommandRequest) -> tuple[int, CommandResult]:
    cat = load_catalog(models_dir=request.catalog_models_dir)
    suite = request.catalog_suite or "zh-core"
    items = list_pending(cat, platform=request.catalog_platform, suite=suite)
    return 0, CommandResult(
        request.command,
        "listed",
        "complete",
        details={"suite": suite, "count": len(items), "pending": items},
    )


def _handle_plan_matrix(request: CommandRequest) -> tuple[int, CommandResult]:
    cat = load_catalog(models_dir=request.catalog_models_dir)
    hw = _load_hardware(request)
    assets = _load_assets(request)
    node_name = request.catalog_node or hw.get("platform", "local")
    plan_bundle = plan_pending_matrix(
        cat,
        hardware=hw,
        node_name=str(node_name),
        assets_scan=assets,
        options=MatrixPlanOptions(
            suite=request.catalog_suite or "zh-core",
            reasoning_mode=request.reasoning_mode or "off",
        ),
    )
    groups = plan_bundle["matrix_plan"].get("groups")
    has_groups = isinstance(groups, list) and len(groups) > 0
    if request.out is not None and has_groups:
        out_path = request.out
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_text(
            json.dumps(plan_bundle["matrix_plan"], ensure_ascii=False, indent=2) + "\n",
            encoding="utf-8",
        )
        plan_bundle["written_plan_path"] = str(out_path)
    status = "planned" if has_groups else "empty"
    return 0, CommandResult(request.command, status, "complete", details=plan_bundle)


def _handle_import_evidence(request: CommandRequest) -> tuple[int, CommandResult]:
    if request.catalog_report is None:
        raise ContractError("report", "import-evidence requires --report")
    target = request.catalog_models_dir or default_models_dir()
    res = import_evidence(request.catalog_report, models_dir=target, artifact_id=request.catalog_artifact_id)
    code = 0 if res["imported"] else 2
    return code, CommandResult(
        request.command,
        "imported" if code == 0 else "rejected",
        "complete" if code == 0 else "incomplete",
        details=res,
    )


def _handle_add(request: CommandRequest) -> tuple[int, CommandResult]:
    if not request.model_source_url or not request.catalog_model_id:
        raise ContractError("catalog_add", "add requires --source and --model")
    target = request.catalog_models_dir or default_models_dir()

    def _run() -> JSONRecord:
        try:
            return add_catalog_entry(
                source_url=request.model_source_url or "",
                model_id=request.catalog_model_id or "",
                models_dir=target,
                options=CatalogAddOptions(
                    artifact_id=request.catalog_artifact_id,
                    title=request.catalog_title,
                    engine=request.catalog_engine or "llama-cpp",
                    quantization=request.catalog_quantization or "",
                    summary_en=request.catalog_summary_en or "",
                    summary_zh=request.catalog_summary_zh or "",
                    token_env=request.model_token_env,
                    proxy_origin=request.proxy_origin,
                    mirror_source_url=request.catalog_mirror_source_url,
                    probe_modelscope_mirror=not request.catalog_no_mirror_probe,
                ),
            )
        except ValueError as exc:
            raise ContractError("catalog_add", str(exc)) from None

    return _run_prepared(request, "catalog add failed", _run, success_status="added")


_HANDLERS: dict[str, _CommandHandler] = {
    "catalog verify": _handle_verify,
    "catalog list": _handle_list,
    "catalog recommend": _handle_recommend_cmd,
    "catalog refresh": _handle_refresh,
    "catalog pending": _handle_pending,
    "catalog plan-matrix": _handle_plan_matrix,
    "catalog import-evidence": _handle_import_evidence,
    "catalog add": _handle_add,
}


def execute(request: CommandRequest) -> tuple[int, CommandResult]:
    handler = _HANDLERS.get(request.command)
    if handler is None:
        raise ContractError("command", f"unsupported catalog command: {request.command}")
    return handler(request)
