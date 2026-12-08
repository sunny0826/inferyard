"""Frozen cross-process protocol constants for InferYard remote node control and tunnels."""

from __future__ import annotations

import hashlib
import hmac
import json
import re
from collections.abc import Sequence
from typing import Any

PROTOCOL_VERSION = 1
DEFAULT_HUB_PORT = 48860
DISCOVERY_MAGIC = "INFERYARD_DISCOVER_V1"
DISCOVERY_MULTICAST_ADDR = "239.255.48.86"
HANDSHAKE_PAIR_LINE = "INFERYARD_PAIR 1\n"
HANDSHAKE_CONTROL_LINE = "INFERYARD_CONTROL 1\n"
HANDSHAKE_TUNNEL_PREFIX = "INFERYARD_TUNNEL 1 "
MAX_CONTROL_LINE_BYTES = 16 * 1024 * 1024

METHOD_NODE_PING = "node.ping"
METHOD_NODE_DEVICE_CHECK = "node.device_check"
METHOD_NODE_ASSETS_SCAN = "node.assets_scan"
METHOD_NODE_MODEL_ROOTS_GET = "node.model_roots_get"
METHOD_NODE_MODEL_ROOTS_SET = "node.model_roots_set"
METHOD_NODE_WORKSPACE_SET = "node.workspace_set"
METHOD_NODE_DOWNLOAD_START = "node.download_start"
METHOD_NODE_DOWNLOAD_LIST = "node.download_list"
METHOD_NODE_DOWNLOAD_CANCEL = "node.download_cancel"
METHOD_NODE_ASSET_DELETE = "node.asset_delete"
METHOD_NODE_CLI_UPGRADE = "node.cli_upgrade"
METHOD_NODE_MIGRATE_RUNTIME = "node.migrate_runtime"

METHOD_SERVICE_LIST = "service.list"
METHOD_SERVICE_START = "service.start"
METHOD_SERVICE_STOP = "service.stop"
METHOD_SERVICE_LOGS = "service.logs"

METHOD_JOB_LIST = "job.list"
METHOD_JOB_START = "job.start"
METHOD_JOB_CANCEL = "job.cancel"
METHOD_JOB_PROGRESS = "job.progress"
METHOD_JOB_SPEED_RESULT = "job.speed_result"
JOB_ACTION_CANDIDATE_RUN = "candidate_run"
JOB_ACTION_CONTEXT_SPEED = "context_speed"

METHOD_REPORT_LIST = "report.list"
METHOD_REPORT_EXPORT = "report.export"
METHOD_WORKSPACE_CLEAN = "workspace.clean"

EVENT_HELLO = "hello"
EVENT_PING = "ping"
EVENT_PONG = "pong"
EVENT_OPEN_TUNNEL = "open_tunnel"
EVENT_SERVICE_UPDATED = "service.updated"
EVENT_SERVICE_EXITED = "service.exited"
EVENT_JOB_UPDATED = "job.updated"
EVENT_JOB_PROGRESS = "job.progress"
EVENT_DEVICE_UPDATED = "device.updated"
EVENT_DOWNLOAD_UPDATED = "download.updated"

PAIRING_OPTION_APPROVE = "approve_pair"
PAIRING_OPTION_REJECT = "reject_pair"
PAIRING_OPTIONS = (PAIRING_OPTION_APPROVE, PAIRING_OPTION_REJECT)
CANCEL_MARKER_FILENAME = "cancel.json"

_STREAM_ID_RE = re.compile(r"^[A-Za-z0-9._-]{1,128}$")
_PAIR_CODE_RE = re.compile(r"^[0-9]{6}$")


def format_tunnel_handshake(stream_id: str) -> str:
    if not _STREAM_ID_RE.match(stream_id):
        raise ValueError("invalid tunnel stream_id")
    return f"{HANDSHAKE_TUNNEL_PREFIX}{stream_id}\n"


def normalize_pair_code(raw: str) -> str:
    cleaned = re.sub(r"[\s-]+", "", raw.strip())
    if not _PAIR_CODE_RE.match(cleaned):
        raise ValueError("pairing code must be 6 digits")
    return cleaned


def _discovery_mac(code: str, nonce: str, msg: str) -> str:
    key = hashlib.scrypt(
        normalize_pair_code(code).encode("ascii"),
        salt=f"inferyard:discover:v1:{nonce}".encode("ascii"),
        n=32768, r=8, p=1, maxmem=64 * 1024 * 1024, dklen=32,
    )
    return hmac.new(key, msg.encode("ascii"), hashlib.sha256).hexdigest()


def discovery_probe_mac(code: str, nonce: str) -> str:
    return _discovery_mac(code, nonce, f"discover:{nonce}")


def discovery_offer_mac(code: str, nonce: str, ca_sha256: str, hub_addrs: Sequence[str]) -> str:
    return _discovery_mac(code, nonce, f"offer:{nonce}:{ca_sha256.strip().lower()}:{','.join(hub_addrs)}")


def encode_ndjson_frame(payload: dict[str, Any]) -> bytes:
    encoded = (json.dumps(payload, ensure_ascii=False, separators=(",", ":")) + "\n").encode("utf-8")
    if len(encoded) > MAX_CONTROL_LINE_BYTES:
        raise ValueError("control frame exceeds maximum allowed size")
    return encoded


def decode_ndjson_frame(line: bytes) -> dict[str, Any]:
    if len(line) > MAX_CONTROL_LINE_BYTES:
        raise ValueError("control frame exceeds maximum allowed size")
    parsed = json.loads(line.decode("utf-8"))
    if not isinstance(parsed, dict):
        raise ValueError("control frame must be a JSON object")
    return parsed
