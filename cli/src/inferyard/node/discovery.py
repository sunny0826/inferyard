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

import psutil

from inferyard.contracts.node_protocol import (
    DEFAULT_HUB_PORT,
    DISCOVERY_MAGIC,
    DISCOVERY_MULTICAST_ADDR,
    discovery_offer_mac,
    discovery_probe_mac,
    normalize_pair_code,
)
from inferyard.node.tls import normalize_fingerprint

_IGNORED_IFACE_PREFIXES = (
    "docker",
    "br-",
    "veth",
    "virbr",
    "cni",
    "flannel",
    "cali",
    "podman",
    "bridge",
    "vmenet",
    "vmnet",
    "vboxnet",
    "awdl",
    "llw",
    "tun",
    "utun",
    "wintun",
    "tailscale",
    "wg",
)
_IGNORED_VETHERNET_TOKENS = ("wsl", "default switch", "dockernat", "nat")


def _is_virtual_bridge(name: str) -> bool:
    lowered = name.strip().lower()
    if lowered.startswith("vethernet"):
        return any(token in lowered for token in _IGNORED_VETHERNET_TOKENS)
    return any(lowered.startswith(prefix) for prefix in _IGNORED_IFACE_PREFIXES)


def _is_filtered_ipv4(ip: ipaddress.IPv4Address) -> bool:
    if ip.is_loopback or ip.is_unspecified or ip.is_multicast or ip.is_link_local:
        return True
    octets = ip.packed
    if octets[0] == 198 and (octets[1] & 0xFE) == 18:
        return True
    return False


def broadcast_targets(port: int = DEFAULT_HUB_PORT) -> list[tuple[str, int]]:
    """Collect directed subnet broadcast, multicast, limited broadcast, and loopback targets."""
    hosts: list[str] = []
    try:
        stats = psutil.net_if_stats()
        addrs = psutil.net_if_addrs()
    except OSError:
        stats, addrs = {}, {}

    for name, entries in addrs.items():
        st = stats.get(name)
        if st is not None and not st.isup:
            continue
        if _is_virtual_bridge(name):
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
                try:
                    iface = ipaddress.IPv4Interface(f"{entry.address}/{entry.netmask}")
                    if iface.network.prefixlen < 31:
                        bcast = str(iface.network.broadcast_address)
                except ValueError:
                    bcast = None
            if bcast and bcast not in hosts:
                hosts.append(bcast)

    for fallback in (DISCOVERY_MULTICAST_ADDR, "255.255.255.255", "127.0.0.1"):
        if fallback not in hosts:
            hosts.append(fallback)
    return [(host, port) for host in hosts]


def _build_probe(code: str) -> tuple[str, bytes]:
    normalized = normalize_pair_code(code)
    nonce = os.urandom(16).hex()
    payload = {
        "magic": DISCOVERY_MAGIC,
        "nonce": nonce,
        "mac": discovery_probe_mac(normalized, nonce),
    }
    return nonce, json.dumps(payload, separators=(",", ":")).encode("utf-8")


def _parse_verified_offer(
    raw: bytes,
    *,
    code: str,
    nonce: str,
    sender_host: str | None = None,
) -> tuple[list[str], str] | None:
    try:
        offer = json.loads(raw.decode("utf-8"))
    except (UnicodeError, json.JSONDecodeError):
        return None
    if not isinstance(offer, dict) or offer.get("magic") != DISCOVERY_MAGIC:
        return None
    if offer.get("nonce") != nonce:
        return None
    raw_addrs = offer.get("hub_addrs")
    raw_ca = offer.get("ca_sha256")
    raw_mac = offer.get("mac")
    if (
        not isinstance(raw_addrs, list)
        or not raw_addrs
        or not all(isinstance(item, str) and item for item in raw_addrs)
        or not isinstance(raw_ca, str)
        or not isinstance(raw_mac, str)
    ):
        return None
    try:
        ca_sha256 = normalize_fingerprint(raw_ca)
    except ValueError:
        return None
    expected_mac = discovery_offer_mac(code, nonce, ca_sha256, raw_addrs)
    if not hmac.compare_digest(raw_mac.strip().lower(), expected_mac):
        return None

    ordered: list[str] = []
    hub_port = offer.get("hub_port")
    if sender_host and isinstance(hub_port, int) and 1 <= hub_port <= 65535:
        direct = f"[{sender_host}]:{hub_port}" if ":" in sender_host else f"{sender_host}:{hub_port}"
        ordered.append(direct)
    for addr in raw_addrs:
        if addr not in ordered:
            ordered.append(addr)
    return ordered, ca_sha256


def _active_lan_ipv4_broadcasts() -> list[tuple[str, str]]:
    """Return ``(local_ipv4, directed_broadcast)`` pairs for active non-TUN LAN interfaces."""
    pairs: list[tuple[str, str]] = []
    try:
        stats = psutil.net_if_stats()
        addrs = psutil.net_if_addrs()
    except OSError:
        return pairs
    for name, entries in addrs.items():
        st = stats.get(name)
        if st is not None and not st.isup:
            continue
        if _is_virtual_bridge(name):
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
                try:
                    iface = ipaddress.IPv4Interface(f"{entry.address}/{entry.netmask}")
                    if iface.network.prefixlen < 31:
                        bcast = str(iface.network.broadcast_address)
                except ValueError:
                    bcast = None
            if bcast and (entry.address, bcast) not in pairs:
                pairs.append((entry.address, bcast))
    return pairs


def _open_discovery_socket(bind_ip: str) -> socket.socket | None:
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
        # On Windows, ICMP Port Unreachable from an unlistening target (e.g. 127.0.0.1
        # during cross-host LAN broadcast) makes the next recvfrom() raise WSAECONNRESET
        # (10054). Disable SIO_UDP_CONNRESET and ignore transient ConnectionResetError.
        sio_udp_connreset = getattr(socket, "SIO_UDP_CONNRESET", None)
        if sio_udp_connreset is not None and hasattr(sock, "ioctl"):
            try:
                sock.ioctl(sio_udp_connreset, False)
            except OSError:
                pass
        sock.bind((bind_ip, 0))
        sock.setblocking(False)
        return sock
    except OSError:
        sock.close()
        return None


def discover_hub_lan(
    code: str,
    *,
    port: int = DEFAULT_HUB_PORT,
    timeout: float = 1.8,
    targets: Sequence[tuple[str, int]] | None = None,
) -> tuple[list[str], str] | None:
    """Broadcast an HMAC-authenticated UDP probe and return ``(hub_addrs, ca_sha256)``."""
    normalized = normalize_pair_code(code)
    nonce, packet = _build_probe(normalized)
    dests = list(targets) if targets is not None else broadcast_targets(port)
    rounds = 3
    round_budget = max(0.15, timeout / rounds)

    sockets: list[tuple[socket.socket, list[tuple[str, int]]]] = []
    default_sock = _open_discovery_socket("0.0.0.0")
    if default_sock is not None:
        sockets.append((default_sock, dests))
    if targets is None:
        for local_ip, bcast in _active_lan_ipv4_broadcasts():
            iface_sock = _open_discovery_socket(local_ip)
            if iface_sock is not None:
                sockets.append(
                    (
                        iface_sock,
                        [
                            (bcast, port),
                            (DISCOVERY_MULTICAST_ADDR, port),
                            ("255.255.255.255", port),
                        ],
                    )
                )
    if not sockets:
        return None

    try:
        overall_deadline = time.monotonic() + max(0.2, timeout)
        raw_sockets = [item[0] for item in sockets]
        for _ in range(rounds):
            if time.monotonic() >= overall_deadline:
                break
            for sock, sock_dests in sockets:
                for host, target_port in sock_dests:
                    try:
                        sock.sendto(packet, (host, target_port))
                    except OSError:
                        continue
            round_deadline = min(overall_deadline, time.monotonic() + round_budget)
            while True:
                remaining = round_deadline - time.monotonic()
                if remaining <= 0:
                    break
                try:
                    readable, _, _ = select.select(raw_sockets, [], [], remaining)
                except OSError:
                    break
                if not readable:
                    break
                for sock in readable:
                    try:
                        data, addr = sock.recvfrom(4096)
                    except (BlockingIOError, ConnectionResetError):
                        continue
                    except OSError:
                        continue
                    sender_ip = addr[0] if isinstance(addr, tuple) and addr else None
                    verified = _parse_verified_offer(
                        data, code=normalized, nonce=nonce, sender_host=sender_ip
                    )
                    if verified is not None:
                        return verified
    finally:
        for sock, _ in sockets:
            try:
                sock.close()
            except OSError:
                pass
    return None


def fetch_pair_info(
    hubs: Sequence[str],
    code: str,
    *,
    timeout: float = 4.0,
) -> tuple[list[str], str] | None:
    """Resolve ``ca_sha256`` from explicit ``--hub`` endpoints via UDP or HTTP ``/pair-info``."""
    from inferyard.node.join import parse_hub

    normalized = normalize_pair_code(code)
    parsed_hubs = [parse_hub(item) for item in hubs]
    udp_found = discover_hub_lan(
        normalized, timeout=min(0.45, timeout), targets=parsed_hubs
    )
    if udp_found is not None:
        merged = list(hubs) + [a for a in udp_found[0] if a not in hubs]
        return merged, udp_found[1]

    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    for raw_hub, (host, port) in zip(hubs, parsed_hubs, strict=False):
        nonce = os.urandom(16).hex()
        mac = discovery_probe_mac(normalized, nonce)
        host_part = f"[{host}]:{port}" if ":" in host else f"{host}:{port}"
        query = urllib.parse.urlencode({"nonce": nonce, "mac": mac})
        url = f"http://{host_part}/pair-info?{query}"
        try:
            with opener.open(url, timeout=timeout) as resp:
                if resp.status != 200:
                    continue
                body = resp.read(8192)
        except (OSError, urllib.error.URLError, ValueError):
            continue
        verified = _parse_verified_offer(body, code=normalized, nonce=nonce, sender_host=host)
        if verified is not None:
            merged = [raw_hub] + [a for a in verified[0] if a != raw_hub]
            return merged, verified[1]
    return None
