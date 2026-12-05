"""Real-boundary integration tests for `inferyard mcp` stdio server and custom bundles CLI.

Invariants covered:
- INV-MCP-01: `inferyard mcp` stdio server handles schema, matrix_validate, lock-guarded
  detached matrix_start (`matrix_already_running`), and matrix_status.
- INV-BUNDLE-02: `inferyard bundles list` and `bundles verify` accept valid custom bundles
  and reject invalid/duplicate case bundles.
"""

from __future__ import annotations

import json
import os
import subprocess
import sys
import threading
import time
from pathlib import Path

from inferyard import __version__
from inferyard.bundles.registry import bundle_bytes
from inferyard.matrix.runner import acquire_output_lock
from inferyard.runtime.lock import _lock


def test_mcp_real_stdio_subprocess_validate_start_lock_and_status(tmp_path: Path) -> None:
    """INV-MCP-01: Real `inferyard mcp` stdio JSON-RPC lifecycle including lock guard."""
    env = {**os.environ, "INFERYARD_NO_DAEMON": "1"}
    proc = subprocess.Popen(
        [sys.executable, "-m", "inferyard", "mcp"],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        env=env,
    )
    assert proc.stdin is not None and proc.stdout is not None

    def rpc(req_id: int, method: str, params: dict | None = None, *, timeout: float = 15.0) -> dict:
        msg = {"jsonrpc": "2.0", "id": req_id, "method": method}
        if params is not None:
            msg["params"] = params
        proc.stdin.write(json.dumps(msg) + "\n")
        proc.stdin.flush()
        holder: list[str] = []

        def _read() -> None:
            holder.append(proc.stdout.readline())

        reader = threading.Thread(target=_read, daemon=True)
        reader.start()
        reader.join(timeout=timeout)
        assert not reader.is_alive(), f"MCP RPC {method!r} timed out after {timeout}s"
        line = holder[0] if holder else ""
        assert line, (
            f"MCP server exited early (rc={proc.poll()}): "
            f"{proc.stderr.read() if proc.stderr else ''}"
        )
        return json.loads(line)

    lock_fd: int | None = None
    try:
        init = rpc(1, "initialize", {"protocolVersion": "2024-11-05", "capabilities": {}})
        assert "serverInfo" in init["result"]

        tools = rpc(2, "tools/list")
        names = {t["name"] for t in tools["result"]["tools"]}
        assert {"schema", "matrix_validate", "matrix_start", "matrix_status"} <= names

        sch = rpc(3, "tools/call", {"name": "schema", "arguments": {"name": "matrix_summary"}})
        assert not sch["result"].get("isError")
        assert "$id" in json.loads(sch["result"]["content"][0]["text"])

        plan = {
            "schema_version": 3,
            "run_id": "mcp-e2e",
            "node": "ci",
            "expected_version": "0.0.0-mismatch",
            "suite": "zh-svg-pelican",
            "reasoning_mode": "off",
            "groups": [
                {
                    "id": "g1",
                    "engines": [
                        {"name": "E", "path": "/nonexistent/llama-server", "family": "llama-cpp"}
                    ],
                    "models": [{"name": "M", "path": "/nonexistent/m.gguf"}],
                    "context_sizes": [4096],
                    "variants": [{"label": "base", "args": []}],
                }
            ],
        }
        val_bad = rpc(4, "tools/call", {"name": "matrix_validate", "arguments": {"plan": plan}})
        val_bad_doc = json.loads(val_bad["result"]["content"][0]["text"])
        assert val_bad_doc["valid"] is False and "version_mismatch" in val_bad_doc["problems"]

        plan["expected_version"] = __version__
        plan_path = tmp_path / "mcp-plan.json"
        plan_path.write_text(json.dumps(plan), encoding="utf-8")
        out_dir = tmp_path / "mcp-out"
        out_dir.mkdir()
        (out_dir / "matrix-plan.json").write_text(json.dumps(plan), encoding="utf-8")
        (out_dir / "state.json").write_text(
            json.dumps(
                {
                    "started_at": "2026-01-01T00:00:00+00:00",
                    "trials": {
                        "g1--e0m0--c4096--base": {
                            "trial_id": "g1--e0m0--c4096--base",
                            "group": "g1",
                            "engine": "E",
                            "model": "M",
                            "context_size": 4096,
                            "variant": "base",
                            "extra_args": [],
                            "suite": "zh-svg-pelican",
                            "status": "smoke_blocked",
                            "reason": "smoke_below_threshold",
                            "passed": None,
                            "total": None,
                            "decode_tokens_per_second": None,
                            "output_tokens_per_second": None,
                            "speed_metric": None,
                            "below_speed_floor": None,
                            "peak_rss_bytes": None,
                            "run_path": None,
                        }
                    },
                    "smoke": {},
                }
            ),
            encoding="utf-8",
        )

        # Holding the output lock must cause matrix_start to reject duplicates.
        lock_fd = acquire_output_lock(out_dir)
        dup = rpc(
            5,
            "tools/call",
            {
                "name": "matrix_start",
                "arguments": {"plan_path": str(plan_path), "out": str(out_dir)},
            },
        )
        assert dup["result"].get("isError") is True
        assert "matrix_already_running" in dup["result"]["content"][0]["text"]
        _lock(lock_fd, release=True)
        os.close(lock_fd)
        lock_fd = None

        # After releasing the lock, matrix_start launches real detached `matrix run` and settles.
        started = rpc(
            6,
            "tools/call",
            {
                "name": "matrix_start",
                "arguments": {"plan_path": str(plan_path), "out": str(out_dir)},
            },
        )
        assert not started["result"].get("isError"), started
        deadline = time.monotonic() + 15.0
        status_doc = {}
        while time.monotonic() < deadline:
            st = rpc(7, "tools/call", {"name": "matrix_status", "arguments": {"out": str(out_dir)}})
            status_doc = json.loads(st["result"]["content"][0]["text"])
            if not status_doc.get("running") and status_doc.get("summary"):
                break
            time.sleep(0.1)
        assert status_doc.get("running") is False, status_doc
        assert status_doc["summary"]["status"] == "partial"
    finally:
        if lock_fd is not None:
            try:
                _lock(lock_fd, release=True)
            finally:
                os.close(lock_fd)
        proc.stdin.close()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)


def test_bundles_list_and_verify_custom_bundle_cli(tmp_path: Path) -> None:
    """INV-BUNDLE-02: Real CLI `bundles list` and `bundles verify` on valid and invalid bundles."""
    env = {**os.environ, "INFERYARD_NO_DAEMON": "1"}
    listed = subprocess.run(
        [sys.executable, "-m", "inferyard", "bundles", "list"],
        capture_output=True,
        text=True,
        env=env,
        check=True,
    )
    list_doc = json.loads(listed.stdout)
    names = {item["name"] for item in list_doc["details"]["items"]}
    assert {"zh-core", "zh-svg-pelican", "zh-smoke", "zh-context-speed"} <= names

    smoke = json.loads(bundle_bytes("zh-smoke").decode("utf-8"))
    custom = dict(smoke, bundle_id="custom-e2e-v1", cases=smoke["cases"][:2], review_records=[])
    valid_path = tmp_path / "valid-custom.json"
    valid_path.write_text(json.dumps(custom, ensure_ascii=False), encoding="utf-8")
    ok = subprocess.run(
        [sys.executable, "-m", "inferyard", "bundles", "verify", str(valid_path)],
        capture_output=True,
        text=True,
        env=env,
    )
    assert ok.returncode == 0, ok.stdout + ok.stderr

    dup_cases = dict(custom, cases=[smoke["cases"][0], smoke["cases"][0]])
    invalid_path = tmp_path / "invalid-custom.json"
    invalid_path.write_text(json.dumps(dup_cases, ensure_ascii=False), encoding="utf-8")
    bad = subprocess.run(
        [sys.executable, "-m", "inferyard", "bundles", "verify", str(invalid_path)],
        capture_output=True,
        text=True,
        env=env,
    )
    assert bad.returncode != 0
