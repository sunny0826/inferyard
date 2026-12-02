from __future__ import annotations

import io
import json
import os
import subprocess
import sys
from pathlib import Path

from inferyard.matrix.runner import MATRIX_LOG, acquire_output_lock
from inferyard.mcp import server, tools


def _plan(**overrides) -> dict:
    plan = {
        "schema_version": 3,
        "run_id": "mx-mcp",
        "node": "n",
        "suite": "zh-core",
        "groups": [
            {
                "id": "g1",
                "engines": [{"name": "E", "path": "/e/llama-server"}],
                "models": [{"name": "M", "path": "/m/m.gguf"}],
                "context_sizes": [4096, 8192],
            }
        ],
    }
    plan.update(overrides)
    return plan


def _session(*messages) -> list[dict]:
    stdin = io.BytesIO(b"".join(json.dumps(m).encode() + b"\n" for m in messages))
    stdout = io.StringIO()
    assert server.serve(stdin, stdout) == 0
    return [json.loads(line) for line in stdout.getvalue().splitlines()]


def _call(name: str, arguments: dict) -> dict:
    (response,) = _session(
        {"jsonrpc": "2.0", "id": 1, "method": "tools/call",
         "params": {"name": name, "arguments": arguments}}
    )
    return response["result"]


def test_handshake_lists_tools_and_ignores_notifications() -> None:
    responses = _session(
        {"jsonrpc": "2.0", "id": 1, "method": "initialize",
         "params": {"protocolVersion": "2025-03-26"}},
        {"jsonrpc": "2.0", "method": "notifications/initialized"},
        {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
        {"jsonrpc": "2.0", "id": 3, "method": "nope"},
    )
    assert [r["id"] for r in responses] == [1, 2, 3]
    assert responses[0]["result"]["protocolVersion"] == "2025-03-26"
    names = {tool["name"] for tool in responses[1]["result"]["tools"]}
    assert names == {"schema", "matrix_validate", "matrix_start", "matrix_status"}
    assert responses[2]["error"]["code"] == -32601


def test_parse_error_and_unknown_tool() -> None:
    stdout = io.StringIO()
    server.serve(io.BytesIO(b"{not json\n"), stdout)
    assert json.loads(stdout.getvalue())["error"]["code"] == -32700
    (response,) = _session(
        {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "x"}}
    )
    assert response["error"]["code"] == -32602


def test_schema_and_validate() -> None:
    assert _call("schema", {"name": "matrix_plan"})["structuredContent"]["type"] == "object"
    report = _call("matrix_validate", {"plan": _plan()})["structuredContent"]
    assert report["valid"] and report["trials"] == ["g1--e0m0--c4096--default",
                                                    "g1--e0m0--c8192--default"]
    stale = _call("matrix_validate", {"plan": _plan(expected_version="0.0.0")})
    assert stale["structuredContent"]["problems"] == ["version_mismatch"]


def test_validate_rejects_credentials_without_echoing_them() -> None:
    plan = _plan()
    plan["groups"][0]["variants"] = [{"label": "bad", "args": ["--api-key", "sk-secret"]}]
    result = _call("matrix_validate", {"plan": plan})
    assert result["isError"] is True
    assert "sk-secret" not in result["content"][0]["text"]


class FakeChild:
    def __init__(self, returncode=None):
        self.pid, self.returncode = 4242, returncode

    def poll(self):
        return self.returncode


def test_start_waits_for_the_run_lock_and_refuses_duplicates(tmp_path: Path, monkeypatch) -> None:
    plan_path, out = tmp_path / "plan.json", tmp_path / "out"
    plan_path.write_text(json.dumps(_plan()), encoding="utf-8")
    spawned, held = [], []

    def spawn(argv, log, token):
        spawned.append(argv)
        held.append(acquire_output_lock(out))  # the child takes the lock, then confirms
        log.write(f"[matrix] started token={token} pid=1\n".encode())
        log.flush()
        return FakeChild()

    monkeypatch.setattr(tools, "_spawn", spawn)
    try:
        started = _call("matrix_start", {"plan_path": str(plan_path), "out": str(out)})
        assert started["structuredContent"]["pid"] == 4242
        assert spawned[0][1:] == ["-m", "inferyard", "matrix", "run", "--plan",
                                  str(plan_path.resolve()), "--out", str(out.resolve())]
        refused = _call("matrix_start", {"plan_path": str(plan_path), "out": str(out)})
        assert refused["isError"] and refused["content"][0]["text"] == "matrix_already_running"
        assert _call("matrix_status", {"out": str(out)})["structuredContent"]["running"]
    finally:
        os.close(held[0])
    assert len(spawned) == 1


def test_start_reports_why_the_run_exited_early(tmp_path: Path, monkeypatch) -> None:
    plan_path, out = tmp_path / "plan.json", tmp_path / "out"
    plan_path.write_text(json.dumps(_plan()), encoding="utf-8")
    blocked = {"command": "matrix run", "status": "blocked", "limitations": ["output_not_empty"]}

    def spawn(argv, log, token):
        log.write((json.dumps(blocked) + "\n").encode())
        log.flush()
        return FakeChild(returncode=2)

    monkeypatch.setattr(tools, "_spawn", spawn)
    result = _call("matrix_start", {"plan_path": str(plan_path), "out": str(out)})
    assert result["isError"] and result["content"][0]["text"] == "output_not_empty"


def test_start_without_confirmation_is_an_error(tmp_path: Path, monkeypatch) -> None:
    plan_path = tmp_path / "plan.json"
    plan_path.write_text(json.dumps(_plan()), encoding="utf-8")
    monkeypatch.setattr(tools, "START_TIMEOUT", 0.3)
    monkeypatch.setattr(tools, "_spawn", lambda argv, log, token: FakeChild())
    result = _call("matrix_start", {"plan_path": str(plan_path), "out": str(tmp_path / "o")})
    assert result["isError"] and "matrix_start_unconfirmed" in result["content"][0]["text"]


def _log(out: Path, *entries) -> None:
    out.mkdir(exist_ok=True)
    text = "".join((e if isinstance(e, str) else json.dumps(e)) + "\n" for e in entries)
    (out / MATRIX_LOG).write_text(text, encoding="utf-8")


def test_status_scopes_result_and_summary_to_the_latest_attempt(tmp_path: Path) -> None:
    out = tmp_path / "out"
    assert _call("matrix_status", {"out": str(out)})["structuredContent"]["outcome"] is None
    assert not out.exists()
    out.mkdir()
    (out / "matrix-summary.json").write_text(json.dumps({"status": "complete"}), "utf-8")
    (out / "state.json").write_text(
        json.dumps({"trials": {"a": {"status": "done"}, "b": {"status": "pending"}}}), "utf-8"
    )
    elsewhere = str(tmp_path / "other" / "matrix-summary.json")
    done = {"command": "matrix run", "status": "complete", "details": {"summary": elsewhere}}
    duplicate = {"command": "matrix run", "status": "blocked",
                 "limitations": ["matrix_already_running"]}
    _log(out, "[matrix] started token=a pid=1", done, duplicate)
    status = _call("matrix_status", {"out": str(out)})["structuredContent"]
    assert status["outcome"] == "complete"
    assert status["summary"] == {"status": "complete"}  # never the path named in the log
    assert status["progress"]["done"] == 1 and status["progress"]["pending"] == 1

    _log(out, "[matrix] started token=a pid=1", done, "[matrix] started token=b pid=2",
         "[matrix] run b")
    status = _call("matrix_status", {"out": str(out)})["structuredContent"]
    assert status["outcome"] == "stopped_without_result"
    assert status["result"] is None and status["summary"] is None


def test_batch_requests_are_answered_as_a_batch() -> None:
    stdout = io.StringIO()
    batch = [{"jsonrpc": "2.0", "id": 1, "method": "ping"},
             {"jsonrpc": "2.0", "method": "notifications/initialized"},
             {"jsonrpc": "2.0", "id": 2, "method": "tools/list"}]
    server.serve(io.BytesIO(json.dumps(batch).encode() + b"\n"), stdout)
    replies = json.loads(stdout.getvalue())
    assert [r["id"] for r in replies] == [1, 2]


def test_cli_mcp_speaks_protocol_on_stdout_only() -> None:
    request = {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {}}
    completed = subprocess.run(
        [sys.executable, "-m", "inferyard", "mcp"],
        input=json.dumps(request) + "\n",
        capture_output=True, text=True, timeout=60, check=True,
    )
    (line,) = completed.stdout.splitlines()
    assert json.loads(line)["result"]["serverInfo"]["name"] == "inferyard"
