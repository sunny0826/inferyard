"""Minimal MCP server over stdio (newline-delimited JSON-RPC 2.0); tools only."""

from __future__ import annotations

import json
import sys

from inferyard import __version__
from inferyard.errors import ContractError

SUPPORTED_VERSIONS = ("2025-06-18", "2025-03-26", "2024-11-05")


def _tool_list() -> list[dict]:
    from inferyard.mcp.tools import TOOLS

    return [
        {"name": name, "description": description, "inputSchema": schema}
        for name, (_handler, description, schema) in TOOLS.items()
    ]


def _call(params: dict) -> dict:
    from inferyard.mcp.tools import TOOLS, ToolError

    entry = TOOLS.get(params.get("name"))
    if entry is None:
        raise LookupError("unknown tool")
    arguments = params.get("arguments") or {}
    try:
        if not isinstance(arguments, dict):
            raise ToolError("arguments must be an object")
        value = entry[0](arguments)
    except (ToolError, ContractError) as exc:
        return {"content": [{"type": "text", "text": str(exc)}], "isError": True}
    except OSError:
        return {"content": [{"type": "text", "text": "io_error"}], "isError": True}
    text = json.dumps(value, ensure_ascii=False)
    return {"content": [{"type": "text", "text": text}], "structuredContent": value}


def handle(message: dict) -> dict | None:
    """Return the JSON-RPC response, or None for notifications."""
    method, request_id = message.get("method"), message.get("id")
    if request_id is None:
        return None
    params = message.get("params") or {}
    try:
        if method == "initialize":
            requested = params.get("protocolVersion")
            result = {
                "protocolVersion": (
                    requested if requested in SUPPORTED_VERSIONS else SUPPORTED_VERSIONS[0]
                ),
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "inferyard", "version": __version__},
            }
        elif method == "ping":
            result = {}
        elif method == "tools/list":
            result = {"tools": _tool_list()}
        elif method == "tools/call":
            result = _call(params)
        else:
            return _error(request_id, -32601, "method not found")
    except LookupError as exc:
        return _error(request_id, -32602, str(exc))
    except Exception:
        return _error(request_id, -32603, "internal_error")
    return {"jsonrpc": "2.0", "id": request_id, "result": result}


def _error(request_id, code: int, message: str) -> dict:
    return {"jsonrpc": "2.0", "id": request_id, "error": {"code": code, "message": message}}


def serve(stdin=None, stdout=None) -> int:
    stdin = stdin or sys.stdin.buffer
    stdout = stdout or sys.stdout
    # Keep the protocol stream clean: anything printed by tool code goes to stderr.
    previous, sys.stdout = sys.stdout, sys.stderr
    try:
        for raw in stdin:
            _serve_line(raw, stdout)
    finally:
        sys.stdout = previous
    return 0


def _dispatch(message) -> dict | None:
    if not isinstance(message, dict):
        return _error(None, -32600, "invalid request")
    return handle(message)


def _serve_line(raw, stdout) -> None:
    line = (raw.decode("utf-8", errors="replace") if isinstance(raw, bytes) else raw).strip()
    if not line:
        return
    try:
        message = json.loads(line)
        if isinstance(message, list) and message:  # JSON-RPC batch (MCP 2025-03-26)
            response = [
                reply
                for item in message
                if (reply := _dispatch(item)) is not None
            ] or None
        else:
            response = _dispatch(message)
    except ValueError:
        response = _error(None, -32700, "parse error")
    if response is not None:
        stdout.write(json.dumps(response, ensure_ascii=False) + "\n")
        stdout.flush()
