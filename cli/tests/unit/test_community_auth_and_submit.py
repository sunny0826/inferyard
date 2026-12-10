from __future__ import annotations

import json
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from typing import TYPE_CHECKING

import pytest

from inferyard.community.auth import auth_status, logout, refresh_access_token
from inferyard.community.submission import project_run_to_submission, submit_benchmark
from inferyard.evidence.storage import EvidenceStore, Redactor

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


def _write_sealed_run(
    run_dir: Path,
    *,
    artifact_id: str = "model-qwen3-0.6b-q8",
    mode: str = "off",
    bundle_label: str = "zh-core-v3 · 3.1.0",
    complete: bool = True,
    inputs_doc: JSONRecord | None = None,
    events_lines: list[JSONRecord] | None = None,
) -> None:
    store = EvidenceStore(run_dir.parent, Redactor(()), run_id=run_dir.name)
    if inputs_doc is not None:
        store.snapshot("inputs.json", inputs_doc)
    if events_lines is not None:
        (run_dir / "events.jsonl").write_text(
            "".join(json.dumps(row, ensure_ascii=False) + "\n" for row in events_lines),
            encoding="utf-8",
        )
    store.snapshot("summary.json", {"selection": {"bundle": "zh-core", "bundle_version": "3.1.0"}})
    store.seal()
    store.close()
    (run_dir / "report").mkdir(parents=True, exist_ok=True)
    studio = {
        "kind": "studio-report.v1",
        "runs": [
            {
                "source": {"run_id": run_dir.name},
                "model": artifact_id,
                "facets": {
                    "bundle_label": bundle_label,
                    "reasoning_mode": mode,
                },
                "profile": {
                    "engine": {"family": "llama-cpp", "backend": "metal"},
                    "machine": {"gpu": "Apple M4 Max", "ram_label": "64GB"},
                },
                "dashboard": {
                    "quality": {
                        "numerator": 108 if complete else 3,
                        "denominator": 120 if complete else 3,
                        "excluded": 0 if complete else 117,
                        "complete": complete,
                    },
                    "throughput": {"decode_tokens_per_second": 72.4},
                    "sampled_peak_rss_bytes": 4_200_000_000,
                },
            }
        ],
    }
    (run_dir / "report" / "studio.json").write_bytes(
        json.dumps(studio, ensure_ascii=False, indent=2).encode("utf-8")
    )


def test_project_run_normalizes_bundle_binds_frozen_model_and_reads_score_event(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    run_dir = tmp_path / "run-01"
    inputs_doc: JSONRecord = {
        "documents": {
            "run": {"payload": {"definition_versions": {"scoring": "phase2.v2"}}},
            "config": {
                "payload": {
                    "generation": {"reasoning_mode": "on"},
                    "model": {
                        "display_name": "SmolLM2 135M Instruct",
                        "local_path": "/Users/alice/.inferyard/models/SmolLM2-135M-Instruct-Q4_K_M.gguf",
                        "repo": "local",
                    },
                }
            },
        }
    }
    _write_sealed_run(
        run_dir,
        artifact_id="SmolLM2 135M Instruct",
        mode="",
        bundle_label="zh-core-v3 · 3.1.0",
        inputs_doc=inputs_doc,
        events_lines=[{"event_type": "score", "data": {"scorer_version": "phase2.v1"}}],
    )
    monkeypatch.setenv("INFERYARD_AUTH_PATH", str(tmp_path / "auth.json"))

    payload = project_run_to_submission(run_dir, visibility="anonymous", note="AC power")
    assert payload["schema_version"] == "community-submission.v1"
    assert payload["artifact_id"] == "model-smollm2-135m"
    assert payload["binding_confidence"] == "catalog_matched"
    assert payload["model_source_ref"] == "SmolLM2-135M-Instruct-Q4_K_M.gguf"
    assert "/Users/" not in str(payload["model_source_ref"])
    assert payload["suite"] == "zh-core"
    assert payload["bundle_version"] == "3.1.0"
    assert payload["scorer_version"] == "phase2.v2"
    assert payload["reasoning_mode"] == "on"
    assert payload["speed_metric"] == "decode_tps"
    assert payload["speed_tps"] == pytest.approx(72.4)
    assert payload["passed"] == 108
    assert payload["total"] == 120
    assert payload["visibility"] == "anonymous"
    assert payload["note"] == "AC power"

    preview = submit_benchmark(run_dir, dry_run=True)
    assert preview["status"] == "previewed"
    assert preview["submission"]["artifact_id"] == "model-smollm2-135m"


def test_incomplete_quality_score_event_and_utf16_note_limit(tmp_path: Path) -> None:
    run_dir = tmp_path / "run-incomplete"
    _write_sealed_run(
        run_dir,
        bundle_label="zh-smoke-v3 · 3.0.0",
        complete=False,
        events_lines=[{"event_type": "score", "data": {"scorer_version": "phase2.v1"}}],
    )
    payload = project_run_to_submission(run_dir)
    assert payload["suite"] == "zh-smoke"
    assert payload["scorer_version"] == "phase2.v1"
    assert payload["passed"] is None
    assert payload["total"] is None
    assert payload["pass_rate"] is None

    with pytest.raises(ValueError, match="280 UTF-16"):
        project_run_to_submission(run_dir, note="😀" * 141)


def test_windows_archive_paths_are_sanitized_and_bound_on_any_os(tmp_path: Path) -> None:
    matched_dir = tmp_path / "win-matched"
    _write_sealed_run(
        matched_dir,
        artifact_id="SmolLM2 135M Instruct",
        inputs_doc={
            "documents": {
                "config": {
                    "payload": {
                        "model": {
                            "display_name": "SmolLM2 135M Instruct",
                            "local_path": r"C:\Users\alice\Models\SmolLM2-135M-Instruct-Q4_K_M.gguf",
                            "repo": "local",
                        }
                    }
                }
            }
        },
    )
    matched = project_run_to_submission(matched_dir)
    assert matched["artifact_id"] == "model-smollm2-135m"
    assert matched["binding_confidence"] == "catalog_matched"
    assert matched["model_source_ref"] == "SmolLM2-135M-Instruct-Q4_K_M.gguf"
    assert "\\" not in str(matched["model_source_ref"])

    custom_dir = tmp_path / "win-custom"
    _write_sealed_run(
        custom_dir,
        artifact_id="Custom Local",
        inputs_doc={
            "documents": {
                "config": {
                    "payload": {
                        "model": {
                            "display_name": "Custom Local",
                            "local_path": r"C:\Users\alice\Models\custom-local.gguf",
                            "repo": "local",
                        }
                    }
                }
            }
        },
    )
    custom = project_run_to_submission(custom_dir)
    assert custom["artifact_id"] == "custom-local"
    assert custom["binding_confidence"] == "unmatched_local"
    assert custom["model_source_ref"] == "custom-local.gguf"
    assert "\\" not in str(custom["artifact_id"])


def test_unsealed_run_is_rejected(tmp_path: Path) -> None:
    run_dir = tmp_path / "unsealed"
    run_dir.mkdir()
    with pytest.raises(ValueError, match="run_not_sealed_missing_manifest"):
        project_run_to_submission(run_dir)


def test_credentials_bound_to_supabase_project_url(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    creds_path = tmp_path / "auth.json"
    creds_path.write_text(
        json.dumps(
            {
                "schema_version": 1,
                "supabase_url": "https://project-a.supabase.co",
                "access_token": "tok-a",
                "refresh_token": "ref-a",
                "user_id": "11111111-1111-1111-1111-111111111111",
                "github_login": "alice",
            }
        ),
        encoding="utf-8",
    )
    monkeypatch.setenv("INFERYARD_AUTH_PATH", str(creds_path))
    monkeypatch.setenv("INFERYARD_SUPABASE_URL", "https://project-a.supabase.co")
    assert auth_status()["authenticated"] is True

    monkeypatch.setenv("INFERYARD_SUPABASE_URL", "https://project-b.supabase.co")
    assert auth_status()["authenticated"] is False
    with pytest.raises(RuntimeError, match="not_authenticated"):
        refresh_access_token()


def test_submit_auto_refreshes_on_401_and_persists_shared_creds(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    run_dir = tmp_path / "run-02"
    _write_sealed_run(run_dir, mode="off")
    creds_path = tmp_path / "auth.json"
    seen_tokens: list[str] = []
    seen_payloads: list[JSONRecord] = []

    class _MockSupabase(BaseHTTPRequestHandler):
        def do_GET(self) -> None:  # noqa: N802
            if self.path == "/auth/v1/user":
                body = json.dumps(
                    {
                        "id": "11111111-1111-1111-1111-111111111111",
                        "identities": [{"provider": "github", "identity_data": {"user_name": "alice"}}],
                    }
                ).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(body)
                return
            self.send_response(404)
            self.end_headers()

        def do_POST(self) -> None:  # noqa: N802
            length = int(self.headers.get("Content-Length", "0"))
            raw = self.rfile.read(length)
            doc = json.loads(raw.decode("utf-8")) if raw else {}
            if self.path == "/auth/v1/token?grant_type=refresh_token":
                assert doc["refresh_token"] == "refresh-1"
                resp = json.dumps({"access_token": "fresh-token", "refresh_token": "refresh-2"}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(resp)
                return
            if self.path == "/functions/v1/inferyard-submit":
                auth = self.headers.get("Authorization", "")
                seen_tokens.append(auth)
                if auth == "Bearer expired-token":
                    self.send_response(401)
                    self.send_header("Content-Type", "application/json")
                    self.end_headers()
                    self.wfile.write(b'{"error":"invalid_or_expired_token"}')
                    return
                seen_payloads.append(doc)
                self.send_response(201)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(b'{"outcome":"created","submission_id":42,"status":"pending","visibility":"public"}')
                return
            self.send_response(404)
            self.end_headers()

        def log_message(self, format: str, *args: object) -> None:  # noqa: A002
            _ = (format, args)

    server = HTTPServer(("127.0.0.1", 0), _MockSupabase)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        base_url = f"http://127.0.0.1:{server.server_address[1]}"
        creds_path.write_text(
            json.dumps(
                {
                    "schema_version": 1,
                    "supabase_url": base_url,
                    "access_token": "expired-token",
                    "refresh_token": "refresh-1",
                    "user_id": "11111111-1111-1111-1111-111111111111",
                    "github_login": "alice",
                }
            ),
            encoding="utf-8",
        )
        monkeypatch.setenv("INFERYARD_AUTH_PATH", str(creds_path))
        monkeypatch.setenv("INFERYARD_SUPABASE_URL", base_url)
        monkeypatch.setenv("INFERYARD_SUPABASE_PUBLISHABLE_KEY", "pk-test")

        assert auth_status()["authenticated"] is True
        res = submit_benchmark(run_dir)
        assert res["outcome"] == "created"
        assert res["submission_id"] == 42
        assert seen_tokens == ["Bearer expired-token", "Bearer fresh-token"]
        assert len(seen_payloads) == 1
        assert json.loads(creds_path.read_text(encoding="utf-8"))["refresh_token"] == "refresh-2"

        assert logout()["removed"] is True
        assert auth_status()["authenticated"] is False
        with pytest.raises(RuntimeError, match="not_authenticated"):
            refresh_access_token()
    finally:
        server.shutdown()
        server.server_close()
