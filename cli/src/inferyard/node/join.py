"""One-time zero-form node pairing over a pinned TLS 1.3 connection."""

from __future__ import annotations

import json
import platform
import socket
import ssl
from contextlib import suppress
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING

from inferyard import __version__
from inferyard.contracts.node_protocol import (
    DEFAULT_HUB_PORT, EVENT_HELLO, EVENT_PING, EVENT_PONG, HANDSHAKE_CONTROL_LINE,
    HANDSHAKE_PAIR_LINE, MAX_CONTROL_LINE_BYTES, PAIRING_OPTION_REJECT, encode_ndjson_frame,
    normalize_pair_code,
)
from inferyard.node.autostart import AutostartManager, installation_marker
from inferyard.node.credentials import load_config, remove_credentials, save_pairing
from inferyard.node.discovery import discover_hub_lan, fetch_pair_info
from inferyard.node.tls import control_context, pair_context, peer_certificates, pinned_ca_pem

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord


class PairingError(RuntimeError):
    def __init__(self, reason: str, message: str = ""):
        super().__init__(message or reason)
        self.reason = reason


def parse_hub(value: str) -> tuple[str, int]:
    value = value.strip()
    if not value or "://" in value or any(c.isspace() for c in value):
        raise ValueError("hub must be host:port")
    if value.startswith("["):
        host, sep, port = value[1:].partition("]:")
        if not sep:
            raise ValueError("hub must be [IPv6]:port")
    else:
        host, sep, port = value.rpartition(":")
        if not sep or ":" in host:
            raise ValueError("hub must be host:port")
    try:
        number = int(port)
    except ValueError as exc:
        raise ValueError("hub port must be an integer") from exc
    if not host or not 1 <= number <= 65535:
        raise ValueError("invalid hub address")
    return host, number


def normalize_hubs(values: list[str] | tuple[str, ...] | str) -> list[str]:
    raw_values = [values] if isinstance(values, str) else values
    rendered = []
    for raw in raw_values:
        for value in raw.split(","):
            host, port = parse_hub(value)
            rendered.append(f"[{host}]:{port}" if ":" in host else f"{host}:{port}")
    result = list(dict.fromkeys(rendered))
    if not result:
        raise ValueError("at least one hub address is required")
    return result


def device_snapshot() -> dict:
    from inferyard.platforms.device_preflight import hardware_snapshot

    try:
        return hardware_snapshot(Path.cwd())
    except (OSError, ValueError, RuntimeError) as exc:
        return {"status": "unavailable", "reason": type(exc).__name__}


def normalized_os_arch() -> tuple[str, str, str]:
    os_name, raw_arch = platform.system().lower(), platform.machine().lower()
    arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(raw_arch, raw_arch)
    return os_name, arch, f"{os_name}/{arch}"


def _device_fields(snapshot: dict) -> dict:
    hardware = {k: v for k in ("cpu_model", "logical_cpus", "memory_total_bytes", "gpu") if (v := snapshot.get(k)) is not None}
    os_name, arch, plat = normalized_os_arch()
    return {
        "hostname": socket.gethostname(), "os": os_name, "arch": arch, "platform": plat,
        "cli_version": __version__,
        "hardware_summary": json.dumps(hardware, ensure_ascii=False, separators=(",", ":")),
        "device_snapshot": snapshot,
    }


def pair_hello(code: str, *, autostart: bool, source_hint: str | None) -> dict:
    return {
        "code": normalize_pair_code(code), **_device_fields(device_snapshot()),
        "autostart_mode": "none" if not autostart else normalized_os_arch()[0],
        "source_hint": source_hint or "",
    }


def node_hello(config: dict, state_dir: Path) -> dict:
    return {
        "node_id": config["node_id"], **_device_fields(device_snapshot()),
        "autostart_installed": (state_dir / "autostart.json").exists(),
    }


def _receive_response(stream) -> dict:
    line = stream.readline(MAX_CONTROL_LINE_BYTES + 1)
    if not line or len(line) > MAX_CONTROL_LINE_BYTES or not line.endswith(b"\n"):
        raise PairingError("pairing_response_invalid")
    try:
        response = json.loads(line)
    except (UnicodeError, json.JSONDecodeError) as exc:
        raise PairingError("pairing_response_invalid") from exc
    if not isinstance(response, dict):
        raise PairingError("pairing_response_invalid")
    return response


def _pair_at(
    hub: str, hello: dict, ca_sha256: str, *, timeout: float, connect_timeout: float | None = None
) -> dict:
    host, port = parse_hub(hub)
    dial_timeout = min(timeout, 5.0 if connect_timeout is None else connect_timeout)
    try:
        with socket.create_connection((host, port), timeout=dial_timeout) as raw:
            raw.settimeout(dial_timeout)
            with pair_context().wrap_socket(raw, server_hostname=host) as tls:
                ca_pem = pinned_ca_pem(peer_certificates(tls), ca_sha256)
                with suppress(OSError, ssl.SSLError):
                    tls.unwrap()
        with socket.create_connection((host, port), timeout=dial_timeout) as raw:
            raw.settimeout(dial_timeout)
            with pair_context(ca_pem).wrap_socket(raw, server_hostname=host) as tls:
                tls.sendall(HANDSHAKE_PAIR_LINE.encode("ascii"))
                tls.sendall(encode_ndjson_frame(hello))
                tls.settimeout(timeout)
                with tls.makefile("rb") as stream:
                    return _receive_response(stream)
    except (OSError, ssl.SSLError, ValueError) as exc:
        raise PairingError("pairing_connection_failed", str(exc)) from exc


def verify_paired_hub(state_dir: Path, hub: str, *, timeout: float = 15, config: dict | None = None) -> None:
    host, port = parse_hub(hub)
    hello = {**node_hello(config or load_config(state_dir), state_dir), "verify_only": True}
    try:
        with socket.create_connection((host, port), timeout=timeout) as raw:
            raw.settimeout(timeout)
            with control_context(state_dir).wrap_socket(raw, server_hostname=host) as tls:
                tls.sendall(HANDSHAKE_CONTROL_LINE.encode("ascii"))
                tls.sendall(encode_ndjson_frame({"event": EVENT_HELLO, "data": hello}))
                tls.sendall(encode_ndjson_frame({"event": EVENT_PING, "data": {}}))
                with tls.makefile("rb") as stream:
                    for _ in range(8):
                        if _receive_response(stream).get("event") == EVENT_PONG:
                            return
                raise PairingError("paired_hub_verification_failed", "missing control pong")
    except (OSError, ssl.SSLError) as exc:
        raise PairingError("paired_hub_verification_failed", str(exc)) from exc


@dataclass(frozen=True, slots=True)
class JoinOptions:
    no_autostart: bool = False
    source_hint: str | None = None
    timeout: float = 120
    discover_port: int | None = None
    autostart_manager: AutostartManager | None = None


def _resolve_candidates(
    hubs: list[str] | tuple[str, ...] | str | None,
    normalized_code: str,
    ca_sha256: str | None,
    opts: JoinOptions,
) -> tuple[list[str], str, str | None]:
    if not (hubs.strip() if isinstance(hubs, str) else hubs):
        discovered = discover_hub_lan(normalized_code, port=opts.discover_port or DEFAULT_HUB_PORT)
        if discovered is None:
            raise PairingError(
                "hub_discovery_timeout", "no active InferYard Studio pairing session found on LAN"
            )
        return normalize_hubs(discovered[0]), ca_sha256 or discovered[1], opts.source_hint or "LAN"
    assert hubs is not None
    candidates, pinned_ca = normalize_hubs(hubs), (ca_sha256 or "").strip()
    if not pinned_ca:
        negotiated = fetch_pair_info(candidates, normalized_code)
        if negotiated is None:
            raise PairingError("pairing_connection_failed", "unable to negotiate pairing session with hub")
        candidates, pinned_ca = normalize_hubs(negotiated[0]), negotiated[1]
    return candidates, pinned_ca, opts.source_hint


def _pair_first_hub(
    candidates: list[str], hello: JSONRecord, pinned_ca: str, *, timeout: float
) -> tuple[JSONRecord, str]:
    errors: list[dict[str, str]] = []
    for hub in candidates:
        try:
            response = _pair_at(hub, hello, pinned_ca, timeout=timeout)
            return response, hub
        except PairingError as exc:
            errors.append({"hub": hub, "reason": exc.reason})
    raise PairingError("pairing_connection_failed", json.dumps(errors))


def _verify_any_hub(state_dir: Path, targets: list[str], config: JSONRecord) -> None:
    last_error: PairingError | None = None
    for target in targets:
        try:
            verify_paired_hub(state_dir, target, config=config)
            return
        except PairingError as exc:
            last_error = exc
    if last_error is not None:
        raise last_error


def _install_join_autostart(
    state_dir: Path, autostart_manager: AutostartManager | None
) -> JSONRecord:
    if autostart_manager is not None:
        return autostart_manager.install()
    from inferyard.node._common import RPCError
    from inferyard.node.runtime_bootstrap import connect_command, ensure_inferyardd

    try:
        bin_path = ensure_inferyardd(state_dir)
    except RPCError as exc:
        raise PairingError(exc.code, exc.message) from exc
    return AutostartManager(state_dir).install(command=connect_command(state_dir, bin_path))


def join(
    *,
    hubs: list[str] | tuple[str, ...] | str | None = None,
    code: str,
    ca_sha256: str | None = None,
    state_dir: Path,
    options: JoinOptions | None = None,
) -> JSONRecord:
    opts = options or JoinOptions()
    normalized_code = normalize_pair_code(code)
    candidates, pinned_ca, source_hint = _resolve_candidates(hubs, normalized_code, ca_sha256, opts)
    hello = pair_hello(normalized_code, autostart=not opts.no_autostart, source_hint=source_hint)
    response, paired_hub = _pair_first_hub(candidates, hello, pinned_ca, timeout=opts.timeout)
    if response.get("decision") == PAIRING_OPTION_REJECT or response.get("ok") is False:
        raise PairingError("pair_rejected", str(response.get("message") or "pairing rejected"))
    if response.get("ok") is not True or response.get("decision") != "approve_pair":
        raise PairingError("pairing_response_invalid")

    config = save_pairing(state_dir, response, ca_sha256=pinned_ca, autostart_mode=hello["autostart_mode"])
    raw_hubs = config.get("hub_addrs")
    hub_addrs = [str(item) for item in raw_hubs] if isinstance(raw_hubs, list) else []
    verify_targets = list(dict.fromkeys([paired_hub, *candidates, *hub_addrs]))
    try:
        _verify_any_hub(state_dir, verify_targets, config)
    except BaseException:
        remove_credentials(state_dir)
        raise

    result: JSONRecord = {
        "node_id": config["node_id"],
        "state_dir": str(state_dir),
        "hub_addrs": hub_addrs,
        "autostart": {"mode": "none"},
    }
    if not opts.no_autostart:
        result["autostart"] = _install_join_autostart(state_dir, opts.autostart_manager)
        installation_marker(state_dir, result["autostart"])
    return result
