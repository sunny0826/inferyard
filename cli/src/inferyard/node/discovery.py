"""Zero-IP LAN UDP broadcast discovery and HTTP pair-info negotiation."""

from __future__ import annotations

import hmac
import ipaddress
import json
import os
import select
import socket
import time
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Sequence
from contextlib import suppress

import psutil

from inferyard.contracts.node_protocol import (
    DEFAULT_HUB_PORT, DISCOVERY_MAGIC, DISCOVERY_MULTICAST_ADDR, discovery_offer_mac,
    discovery_probe_mac, normalize_pair_code,
)
from inferyard.node.tls import normalize_fingerprint

_IGNORED_IFACE_PREFIXES = (
    "docker", "br-", "veth", "virbr", "cni", "flannel", "cali", "podman", "bridge",
    "vmenet", "vmnet", "vboxnet", "awdl", "llw", "tun", "utun", "wintun", "tailscale", "wg",
)
_IGNORED_VETHERNET_TOKENS = ("wsl", "default switch", "dockernat", "nat")


def _is_virtual_bridge(name: str) -> bool:
    lowered = name.strip().lower()
    if lowered.startswith("vethernet"):
        return any(token in lowered for token in _IGNORED_VETHERNET_TOKENS)
    return any(lowered.startswith(prefix) for prefix in _IGNORED_IFACE_PREFIXES)


def _is_filtered_ipv4(ip: ipaddress.IPv4Address) -> bool:
    octets = ip.packed
    return (
        ip.is_loopback
        or ip.is_unspecified
        or ip.is_multicast
        or ip.is_link_local
        or (octets[0] == 198 and (octets[1] & 0xFE) == 18)
    )


def _broadcast_targets_from_pairs(
    lan_pairs: Sequence[tuple[str, str]], port: int = DEFAULT_HUB_PORT
) -> list[tuple[str, int]]:
    hosts = list(dict.fromkeys([*(b for _, b in lan_pairs if b), DISCOVERY_MULTICAST_ADDR, "255.255.255.255", "127.0.0.1"]))
    return [(host, port) for host in hosts]


def broadcast_targets(port: int = DEFAULT_HUB_PORT) -> list[tuple[str, int]]:
    """Collect directed subnet broadcast, multicast, limited broadcast, and loopback targets."""
    return _broadcast_targets_from_pairs(_active_lan_ipv4_broadcasts(), port)


def _build_probe(code: str) -> tuple[str, bytes]:
    nonce = os.urandom(16).hex()
    payload = {"magic": DISCOVERY_MAGIC, "nonce": nonce, "mac": discovery_probe_mac(normalize_pair_code(code), nonce)}
    return nonce, json.dumps(payload, separators=(",", ":")).encode("utf-8")


def _parse_verified_offer(
    raw: bytes, *, code: str, nonce: str, sender_host: str | None = None
) -> tuple[list[str], str] | None:
    try:
        offer = json.loads(raw.decode("utf-8"))
    except (UnicodeError, json.JSONDecodeError):
        return None
    if not isinstance(offer, dict) or offer.get("magic") != DISCOVERY_MAGIC or offer.get("nonce") != nonce:
        return None
    raw_addrs, raw_ca, raw_mac = offer.get("hub_addrs"), offer.get("ca_sha256"), offer.get("mac")
    if (
        not isinstance(raw_addrs, list) or not raw_addrs
        or not all(isinstance(item, str) and item for item in raw_addrs)
        or not isinstance(raw_ca, str) or not isinstance(raw_mac, str)
    ):
        return None
    try:
        ca_sha256 = normalize_fingerprint(raw_ca)
    except ValueError:
        return None
    if not hmac.compare_digest(raw_mac.strip().lower(), discovery_offer_mac(code, nonce, ca_sha256, raw_addrs)):
        return None

    ordered: list[str] = []
    hub_port = offer.get("hub_port")
    if sender_host and isinstance(hub_port, int) and 1 <= hub_port <= 65535:
        ordered.append(f"[{sender_host}]:{hub_port}" if ":" in sender_host else f"{sender_host}:{hub_port}")
    return list(dict.fromkeys([*ordered, *raw_addrs])), ca_sha256


def _active_lan_ipv4_broadcasts() -> list[tuple[str, str]]:
    """Return ``(local_ipv4, directed_broadcast)`` pairs for active non-TUN LAN interfaces."""
    pairs: list[tuple[str, str]] = []
    try:
        stats, addrs = psutil.net_if_stats(), psutil.net_if_addrs()
    except OSError:
        return pairs
    for name, entries in addrs.items():
        if ((st := stats.get(name)) is not None and not st.isup) or _is_virtual_bridge(name):
            continue
        for entry in entries:
            if entry.family != socket.AF_INET or not entry.address:
                continue
            try:
                ip = ipaddress.IPv4Address(entry.address)
            except ipaddress.AddressValueError:
                continue
            if _is_filtered_ipv4(ip):
                continue
            bcast = entry.broadcast
            if not bcast and entry.netmask:
                with suppress(ValueError):
                    iface = ipaddress.IPv4Interface(f"{entry.address}/{entry.netmask}")
                    if iface.network.prefixlen < 31:
                        bcast = str(iface.network.broadcast_address)
            if bcast and (entry.address, bcast) not in pairs:
                pairs.append((entry.address, bcast))
    return pairs


def _open_discovery_socket(bind_ip: str) -> socket.socket | None:
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
        if (sio := getattr(socket, "SIO_UDP_CONNRESET", None)) is not None and callable(
            ioctl := getattr(sock, "ioctl", None)
        ):
            with suppress(OSError):
                ioctl(sio, False)
        sock.bind((bind_ip, 0))
        sock.setblocking(False)
        return sock
    except OSError:
        sock.close()
        return None


def discover_hub_lan(
    code: str, *, port: int = DEFAULT_HUB_PORT, timeout: float = 1.8,
    targets: Sequence[tuple[str, int]] | None = None,
) -> tuple[list[str], str] | None:
    """Broadcast an HMAC-authenticated UDP probe and return ``(hub_addrs, ca_sha256)``."""
    normalized = normalize_pair_code(code)
    nonce, packet = _build_probe(normalized)
    lan_pairs = _active_lan_ipv4_broadcasts() if targets is None else []
    dests = list(targets) if targets is not None else _broadcast_targets_from_pairs(lan_pairs, port)
    rounds, round_budget = 3, max(0.15, timeout / 3)

    sockets: list[tuple[socket.socket, list[tuple[str, int]]]] = []
    if (default_sock := _open_discovery_socket("0.0.0.0")) is not None:
        sockets.append((default_sock, dests))
    for local_ip, bcast in lan_pairs:
        if (iface_sock := _open_discovery_socket(local_ip)) is not None:
            sockets.append((iface_sock, [(bcast, port), (DISCOVERY_MULTICAST_ADDR, port), ("255.255.255.255", port)]))
    if not sockets:
        return None

    try:
        overall_deadline = time.monotonic() + max(0.2, timeout)
        raw_sockets = [s for s, _ in sockets]
        for _ in range(rounds):
            if time.monotonic() >= overall_deadline:
                break
            for sock, sock_dests in sockets:
                for dest in sock_dests:
                    with suppress(OSError):
                        sock.sendto(packet, dest)
            round_deadline = min(overall_deadline, time.monotonic() + round_budget)
            while (remaining := round_deadline - time.monotonic()) > 0:
                try:
                    readable, _, _ = select.select(raw_sockets, [], [], remaining)
                except OSError:
                    break
                if not readable:
                    break
                for sock in readable:
                    try:
                        data, addr = sock.recvfrom(4096)
                    except OSError:
                        continue
                    sender_ip = addr[0] if isinstance(addr, tuple) and addr else None
                    if (verified := _parse_verified_offer(data, code=normalized, nonce=nonce, sender_host=sender_ip)) is not None:
                        return verified
    finally:
        for sock, _ in sockets:
            with suppress(OSError):
                sock.close()
    return None


def fetch_pair_info(hubs: Sequence[str], code: str, *, timeout: float = 4.0) -> tuple[list[str], str] | None:
    """Resolve ``ca_sha256`` from explicit ``--hub`` endpoints via UDP or HTTP ``/pair-info``."""
    from inferyard.node.join import parse_hub

    normalized = normalize_pair_code(code)
    parsed_hubs = [parse_hub(item) for item in hubs]
    if (udp_found := discover_hub_lan(normalized, timeout=min(0.45, timeout), targets=parsed_hubs)) is not None:
        return list(dict.fromkeys([*hubs, *udp_found[0]])), udp_found[1]

    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    for raw_hub, (host, port) in zip(hubs, parsed_hubs, strict=False):
        nonce = os.urandom(16).hex()
        host_part = f"[{host}]:{port}" if ":" in host else f"{host}:{port}"
        url = f"http://{host_part}/pair-info?{urllib.parse.urlencode({'nonce': nonce, 'mac': discovery_probe_mac(normalized, nonce)})}"
        try:
            with opener.open(url, timeout=timeout) as resp:
                if resp.status != 200:
                    continue
                body = resp.read(8192)
        except (OSError, urllib.error.URLError, ValueError):
            continue
        if (verified := _parse_verified_offer(body, code=normalized, nonce=nonce, sender_host=host)) is not None:
            return list(dict.fromkeys([raw_hub, *verified[0]])), verified[1]
    return None
