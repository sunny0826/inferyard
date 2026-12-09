"""Unit tests for report export provenance, allowed-root guards, and RPC worker error shaping."""

from __future__ import annotations

from pathlib import Path

import pytest

from inferyard.contracts.validation import validate_document
from inferyard.node._common import RPCError
from inferyard.node.report_export import export_report
from inferyard.node.rpc_workers import _error_payload, _handle_report_export
from inferyard.provisioning.preparation_io import PreparationError
from tests.helpers import fixture_run


def test_raw_and_existing_report_exports_have_distinct_provenance(tmp_path: Path) -> None:
    run = fixture_run(tmp_path / "run")
    raw = export_report(state_dir=tmp_path / "state", run_path=str(run), out=str(tmp_path / "raw"))
    assert raw["verified_from_raw"] is True
    assert raw["verification"] == "raw_evidence"
    assert raw["report"]["schema_version"] == 3
    assert raw["rerunnable_run_paths"] == [str(run.resolve())]
    assert raw["resumable_run_paths"] == []
    validate_document("studio_report", raw["report"])

    existing = export_report(
        state_dir=tmp_path / "state", report_path=raw["path"], out=str(tmp_path / "existing")
    )
    assert existing["verified_from_raw"] is False
    assert existing["verification"] == "schema_only"
    assert existing["report"] == raw["report"]
    assert existing["rerunnable_run_paths"] == [str(run.resolve())]
    assert existing["resumable_run_paths"] == []

    synced = export_report(state_dir=tmp_path / "state", report_path=raw["path"])
    assert (
        synced["path"],
        synced["report"],
        synced["rerunnable_run_paths"],
        synced["resumable_run_paths"],
    ) == (raw["path"], raw["report"], [str(run.resolve())], [])
    assert not (tmp_path / "state" / "reports").exists()


def test_report_export_rejects_paths_outside_allowed_roots(tmp_path: Path) -> None:
    state_dir = tmp_path / "state"
    workspace = state_dir / "workspace"
    outside = tmp_path / "outside"
    outside.mkdir()
    for params in (
        {"report_path": str(outside)},
        {"run_path": str(outside)},
        {"run_paths": [str(outside)]},
        {"report_path": str(state_dir / "reports" / "rep-1"), "out": str(outside / "pwn")},
    ):
        with pytest.raises(ValueError, match="outside_allowed_roots"):
            _handle_report_export(
                {"state_dir": str(state_dir), "workspace": str(workspace), **params}
            )


@pytest.mark.parametrize(
    ("exc", "want"),
    [
        (
            PreparationError(
                "model_context_unsupported",
                details={"requested_context_size": 65536, "max_context_size": 32768},
            ),
            {
                "code": "model_context_unsupported",
                "message": "model_context_unsupported",
                "details": {"requested_context_size": 65536, "max_context_size": 32768},
            },
        ),
        (
            RPCError("rate_limited", "slow down", details={"retry_after": 5}),
            {"code": "rate_limited", "message": "slow down", "details": {"retry_after": 5}},
        ),
        (
            ValueError("bad proxy https://bob:secretpw@10.0.0.2:8080\x1b[31m\x07"),
            {"code": "invalid_params", "message": "bad proxy https://***@10.0.0.2:8080"},
        ),
        (
            RuntimeError("upstream failed with Bearer sk-topsecret12345678\nline2"),
            {"code": "operation_failed", "message": "upstream failed with Bearer *** line2"},
        ),
    ],
)
def test_rpc_worker_error_payload_preserves_codes_and_redacts_secrets(
    exc: BaseException, want: dict
) -> None:
    assert _error_payload(exc) == want
