from __future__ import annotations

import hashlib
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


def _write_sealed_run(run_dir: Path, *, artifact_id: str = "model-qwen3-0.6b-q8", mode: str = "off") -> None:
    store = EvidenceStore(run_dir.parent, Redactor(()), run_id=run_dir.name)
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
                    "bundle_label": "zh-core · 3.1.0",
                    "scorer_version": "phase2.v3",
                    "reasoning_mode": mode,
                },
                "profile": {
                    "engine": {"family": "llama-cpp", "backend": "metal"},
                    "machine": {"gpu": "Apple M4 Max", "ram_label": "64GB"},
                },
                "dashboard": {
                    "quality": {"numerator": 108, "denominator": 120, "complete": True},
                    "throughput": {"decode_tokens_per_second": 72.4},
                    "sampled_peak_rss_bytes": 4_200_000_000,
                },
            }
        ],
    }
    studio_bytes = json.dumps(studio, ensure_ascii=False, indent=2).encode("utf-8")
    (run_dir / "report" / "studio.json").write_bytes(studio_bytes)


def test_project_run_and_dry_run_submit(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    run_dir = tmp_path / "run-01"
    _write_sealed_run(run_dir, mode="on")
    monkeypatch.setenv("INFERYARD_AUTH_PATH", str(tmp_path / "auth.json"))

    payload = project_run_to_submission(run_dir, visibility="anonymous", note="AC power")
    assert payload["schema_version"] == "community-submission.v1"
    assert payload["artifact_id"] == "model-qwen3-0.6b-q8"
    assert payload["binding_confidence"] == "catalog_matched"
    assert payload["suite"] == "zh-core"
    assert payload["bundle_version"] == "3.1.0"
    assert payload["reasoning_mode"] == "on"
    assert payload["speed_metric"] == "decode_tps"
    assert payload["speed_tps"] == pytest.approx(72.4)
    assert payload["passed"] == 108
    assert payload["total"] == 120
    assert payload["visibility"] == "anonymous"
    assert payload["note"] == "AC power"

    preview = submit_benchmark(run_dir, dry_run=True)
    assert preview["status"] == "previewed"
    assert preview["submission"]["artifact_id"] == "model-qwen3-0.6b-q8"


def test_unsealed_run_is_rejected(tmp_path: Path) -> None:
    run_dir = tmp_path / "unsealed"
    run_dir.mkdir()
    with pytest.raises(ValueError, match="run_not_sealed_missing_manifest"):
        project_run_to_submission(run_dir)


def test_submit_auto_refreshes_on_401_and_persists_shared_creds(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch,
) -> None:
    run_dir = tmp_path / "run-02"
    _write_sealed_run(run_dir, mode="off")
    creds_path = tmp_path / "auth.json"
    creds_path.write_text(
        json.dumps(
            {
                "schema_version": 1,
                "access_token": "expired-token",
                "refresh_token": "refresh-1",
                "user_id": "11111111-1111-1111-1111-111111111111",
                "github_login": "alice",
            }
        ),
        encoding="utf-8",
    )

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

        # Logout removes file cleanly
        assert logout()["removed"] is True
        assert auth_status()["authenticated"] is False
        with pytest.raises(RuntimeError, match="not_authenticated"):
            refresh_access_token()
    finally:
        server.shutdown()
        server.server_close()
