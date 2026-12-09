"""Freeze and reload submission-time CommandRequest snapshots for queued jobs."""

from __future__ import annotations

import base64
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard.contracts.validation import Document, json_bytes
from inferyard.evidence.storage import atomic_bytes
from inferyard.node._common import read_json_dict, write_atomic_json

if TYPE_CHECKING:
    from inferyard.application.types import CommandRequest
    from inferyard.config.loader import LoadedConfig
    from inferyard.contracts.json_digest import JSONRecord, JSONValue

PREPARED_REQUEST_FILE = "_prepared_request.json"
PREPARED_FROZEN_PLAN_DIR = "_prepared_frozen_plan"


def _copy_frozen_plan_bundle(source: Path, dest_dir: Path) -> Path:
    from inferyard.config.plan_inputs import read_frozen_plan_with_artifacts, source_bytes

    plan, _, artifacts = read_frozen_plan_with_artifacts(source)
    dest_dir.mkdir(parents=True, exist_ok=True)
    references = [w[k] for w in plan["experiment"]["workloads"] for k in ("config", "bundle")]
    references += [b["config"] for b in plan["runtime_bindings"]]
    for ref in references:
        if ref["path"] not in artifacts:
            _, artifacts[ref["path"]] = source_bytes(source.parent, ref)
    for name, raw in artifacts.items():
        path = dest_dir / name
        path.parent.mkdir(parents=True, exist_ok=True)
        atomic_bytes(path, raw)
    plan_file = dest_dir / "plan.json"
    atomic_bytes(plan_file, json_bytes(plan))
    return plan_file


def save_prepared_command_request(job_dir: Path, request: CommandRequest) -> None:
    """Persist validated config, bundle, and frozen plan bundle at job submission time."""
    frozen_copy: str | None = None
    if request.frozen_plan is not None:
        frozen_copy = str(_copy_frozen_plan_bundle(request.frozen_plan, job_dir / PREPARED_FROZEN_PLAN_DIR))
    loaded_payload: JSONRecord | None = None
    if request.config is not None:
        cfg_src = request.config.configuration_source()
        raw_data = cfg_src.get("data")
        loaded_payload = {
            "source": str(request.config.source) if request.config.source is not None else None,
            "config": request.config.config.to_dict(),
            "bundle": request.config.bundle.to_dict(),
            "source_data_b64": base64.b64encode(raw_data).decode("ascii") if isinstance(raw_data, bytes) else None,
            "source_media_type": cfg_src.get("media_type"),
            "source_missing_reason": cfg_src.get("missing_reason"),
        }
    snapshot: JSONRecord = {
        "command": request.command,
        "from_run": str(request.from_run) if request.from_run is not None else None,
        "endpoint_url": request.endpoint_url,
        "server_pid": request.server_pid,
        "service_binding_path": str(request.service_binding_path) if request.service_binding_path is not None else None,
        "output_root": str(request.output_root) if request.output_root is not None else None,
        "frozen_plan": frozen_copy,
        "loaded": loaded_payload,
    }
    write_atomic_json(job_dir / PREPARED_REQUEST_FILE, snapshot)


def _load_prepared_loaded_config(raw: JSONRecord) -> LoadedConfig:
    from inferyard.config.loader import LoadedConfig

    raw_src = raw.get("source")
    raw_b64 = raw.get("source_data_b64")
    raw_media = raw.get("source_media_type")
    raw_missing = raw.get("source_missing_reason")
    cfg_dict = raw.get("config")
    bnd_dict = raw.get("bundle")
    if not isinstance(cfg_dict, dict) or not isinstance(bnd_dict, dict):
        raise ValueError("corrupt prepared job snapshot")
    return LoadedConfig(
        source=Path(raw_src) if isinstance(raw_src, str) and raw_src else None,
        config=Document.parse("config", cfg_dict),
        bundle=Document.parse("bundle", bnd_dict),
        source_data=base64.b64decode(raw_b64.encode("ascii")) if isinstance(raw_b64, str) else None,
        source_media_type=raw_media if isinstance(raw_media, str) else None,
        source_missing_reason=raw_missing if isinstance(raw_missing, str) else None,
    )


def _optional_path(raw: JSONValue) -> Path | None:
    return Path(raw) if isinstance(raw, str) and raw else None


def load_prepared_command_request(job_dir: Path) -> CommandRequest | None:
    """Reconstruct a CommandRequest from the submission-time snapshot if present."""
    from inferyard.application.types import CommandRequest

    doc = read_json_dict(job_dir / PREPARED_REQUEST_FILE)
    if doc is None:
        return None
    raw_loaded = doc.get("loaded")
    loaded = _load_prepared_loaded_config(raw_loaded) if isinstance(raw_loaded, dict) else None
    raw_ep = doc.get("endpoint_url")
    raw_pid = doc.get("server_pid")
    return CommandRequest(
        str(doc.get("command") or "run"),
        config=loaded,
        from_run=_optional_path(doc.get("from_run")),
        endpoint_url=raw_ep if isinstance(raw_ep, str) else None,
        server_pid=raw_pid if isinstance(raw_pid, int) else None,
        service_binding_path=_optional_path(doc.get("service_binding_path")),
        frozen_plan=_optional_path(doc.get("frozen_plan")),
        output_root=_optional_path(doc.get("output_root")),
    )
