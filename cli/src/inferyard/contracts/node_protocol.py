"""Frozen cross-process protocol constants for InferYard remote node control and tunnels.

Mirrors ``studio/internal/remote/api.go`` so Studio (Go) and CLI Node Agent (Python)
stay byte-for-byte compatible across parallel implementation lanes.
"""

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

MAX_CONTROL_LINE_BYTES = 16 * 1024 * 1024  # 16 MiB

# Control-plane RPC methods (Studio -> Agent).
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

# Control-plane one-way events.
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

# Explicit option-based pairing decisions (never boolean).
PAIRING_OPTION_APPROVE = "approve_pair"
PAIRING_OPTION_REJECT = "reject_pair"
PAIRING_OPTIONS = (PAIRING_OPTION_APPROVE, PAIRING_OPTION_REJECT)

# Cooperative job cancellation marker filename inside jobs/<job_id>/.
CANCEL_MARKER_FILENAME = "cancel.json"

_STREAM_ID_RE = re.compile(r"^[A-Za-z0-9._-]{1,128}$")
_PAIR_CODE_RE = re.compile(r"^[0-9]{6}$")


def format_tunnel_handshake(stream_id: str) -> str:
    """Return the validated wire handshake line for an on-demand TUNNEL stream."""
    if not _STREAM_ID_RE.match(stream_id):
        raise ValueError("invalid tunnel stream_id")
    return f"{HANDSHAKE_TUNNEL_PREFIX}{stream_id}\n"


def normalize_pair_code(raw: str) -> str:
    """Strip dashes/spaces and validate a 6-digit one-time pairing code."""
    cleaned = re.sub(r"[\s-]+", "", raw.strip())
    if not _PAIR_CODE_RE.match(cleaned):
        raise ValueError("pairing code must be 6 digits")
    return cleaned


_DISCOVERY_SCRYPT_N = 32768
_DISCOVERY_SCRYPT_R = 8
_DISCOVERY_SCRYPT_P = 1
_DISCOVERY_SCRYPT_MAXMEM = 64 * 1024 * 1024
_DISCOVERY_SCRYPT_DKLEN = 32


def _discovery_mac_key(code: str, nonce: str) -> bytes:
    """Derive a memory-hard key from a 6-digit pairing code and per-probe nonce."""
    return hashlib.scrypt(
        normalize_pair_code(code).encode("ascii"),
        salt=f"inferyard:discover:v1:{nonce}".encode("ascii"),
        n=_DISCOVERY_SCRYPT_N,
        r=_DISCOVERY_SCRYPT_R,
        p=_DISCOVERY_SCRYPT_P,
        maxmem=_DISCOVERY_SCRYPT_MAXMEM,
        dklen=_DISCOVERY_SCRYPT_DKLEN,
    )


def discovery_probe_mac(code: str, nonce: str) -> str:
    """Compute scrypt-keyed HMAC-SHA256 authenticating a LAN discovery probe for ``code``."""
    key = _discovery_mac_key(code, nonce)
    msg = f"discover:{nonce}".encode("ascii")
    return hmac.new(key, msg, hashlib.sha256).hexdigest()


def discovery_offer_mac(
    code: str, nonce: str, ca_sha256: str, hub_addrs: Sequence[str]
) -> str:
    """Compute scrypt-keyed HMAC-SHA256 authenticating a Studio Hub discovery offer."""
    key = _discovery_mac_key(code, nonce)
    joined = ",".join(hub_addrs)
    msg = f"offer:{nonce}:{ca_sha256.strip().lower()}:{joined}".encode("ascii")
    return hmac.new(key, msg, hashlib.sha256).hexdigest()


def encode_ndjson_frame(payload: dict[str, Any]) -> bytes:
    """Serialize one control-plane NDJSON frame as UTF-8 bytes with trailing newline."""
    encoded = (json.dumps(payload, ensure_ascii=False, separators=(",", ":")) + "\n").encode(
        "utf-8"
    )
    if len(encoded) > MAX_CONTROL_LINE_BYTES:
        raise ValueError("control frame exceeds maximum allowed size")
    return encoded


def decode_ndjson_frame(line: bytes) -> dict[str, Any]:
    """Decode one UTF-8 NDJSON control frame and enforce JSON object structure."""
    if len(line) > MAX_CONTROL_LINE_BYTES:
        raise ValueError("control frame exceeds maximum allowed size")
    parsed = json.loads(line.decode("utf-8"))
    if not isinstance(parsed, dict):
        raise ValueError("control frame must be a JSON object")
    return parsed
