import json
import os
import shutil
import socket
import ssl
import subprocess
import threading

import pytest

from inferyard.contracts.node_protocol import (
    DISCOVERY_MAGIC,
    discovery_offer_mac,
    discovery_probe_mac,
)
from inferyard.node.join import PairingError, _pair_at, join
from inferyard.node.tls import der_from_pem, spki_sha256


def certificates(tmp_path, signed_by_ca=True):
    if shutil.which("openssl") is None:
        pytest.skip("openssl is required for mTLS loopback tests")
    ca_key, ca = tmp_path / "ca.key", tmp_path / "ca.pem"
    key, csr, cert = tmp_path / "node.key", tmp_path / "node.csr", tmp_path / "node.pem"
    subprocess.run(
        ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", str(ca_key),
         "-out", str(ca), "-subj", "/CN=InferYard Test CA", "-days", "1"],
        check=True, capture_output=True,
    )
    if signed_by_ca:
        subprocess.run(
            ["openssl", "req", "-newkey", "rsa:2048", "-nodes", "-keyout", str(key),
             "-out", str(csr), "-subj", "/CN=127.0.0.1",
             "-addext", "subjectAltName=IP:127.0.0.1"],
            check=True, capture_output=True,
        )
        extensions = tmp_path / "san.ext"
        extensions.write_text("subjectAltName=IP:127.0.0.1\nbasicConstraints=critical,CA:FALSE\n")
        subprocess.run(
            ["openssl", "x509", "-req", "-in", str(csr), "-CA", str(ca), "-CAkey", str(ca_key),
             "-CAcreateserial", "-out", str(cert), "-days", "1", "-extfile", str(extensions)],
            check=True, capture_output=True,
        )
    else:
        subprocess.run(
            ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", str(key),
             "-out", str(cert), "-subj", "/CN=127.0.0.1", "-days", "1",
             "-addext", "subjectAltName=IP:127.0.0.1"],
            check=True, capture_output=True,
        )
    fullchain = tmp_path / "fullchain.pem"
    fullchain.write_text(cert.read_text() + ca.read_text())
    return {
        "ca": ca, "key": key, "cert": cert, "fullchain": fullchain,
        "fingerprint": spki_sha256(der_from_pem(ca.read_text())),
    }


def server_context(paths):
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.minimum_version = ssl.TLSVersion.TLSv1_3
    context.load_cert_chain(paths["fullchain"], paths["key"])
    return context


def optional_line(stream):
    try:
        return stream.readline()
    except (ConnectionError, OSError):
        return b""


def response_for(paths, decision):
    if decision == "reject_pair":
        return {"ok": False, "decision": decision, "message": "rejected by user"}
    return {
        "ok": True,
        "decision": decision,
        "node_id": "node-test",
        "ca_cert_pem": paths["ca"].read_text(),
        "client_cert_pem": paths["cert"].read_text(),
        "client_key_pem": paths["key"].read_text(),
        "hub_addrs": [],
    }


def test_pairing_approval_persists_restricted_credentials(tmp_path, monkeypatch):
    paths = certificates(tmp_path)
    listener = socket.socket()
    listener.bind(("127.0.0.1", 0))
    listener.listen(3)
    port = listener.getsockname()[1]
    observed = []

    def serve():
        for index in range(3):
            raw, _ = listener.accept()
            with raw:
                context = server_context(paths)
                if index == 2:
                    context.verify_mode = ssl.CERT_REQUIRED
                    context.load_verify_locations(cafile=str(paths["ca"]))
                try:
                    with context.wrap_socket(raw, server_side=True) as tls:
                        stream = tls.makefile("rb")
                        line = optional_line(stream)
                        observed.append(line)
                        if line == b"INFERYARD_PAIR 1\n":
                            hello = json.loads(stream.readline())
                            assert hello["code"] == "839204"
                            response = response_for(paths, "approve_pair")
                            response["hub_addrs"] = [f"127.0.0.1:{port}"]
                            tls.sendall((json.dumps(response) + "\n").encode())
                        elif line == b"INFERYARD_CONTROL 1\n":
                            hello = json.loads(stream.readline())
                            assert hello["event"] == "hello"
                            assert hello["data"]["hardware_summary"]
                            assert json.loads(stream.readline())["event"] == "ping"
                            tls.sendall(b'{"event":"pong","data":{}}\n')
                        try:
                            tls.unwrap()
                        except (OSError, ssl.SSLError):
                            pass
                except (ConnectionError, ssl.SSLError, OSError):
                    if len(observed) <= index:
                        observed.append(b"")
        listener.close()

    thread = threading.Thread(target=serve, daemon=True)
    thread.start()
    monkeypatch.setattr("inferyard.node.join.device_snapshot", lambda: {"cpu_model": "test"})
    state = tmp_path / "state"
    result = join(
        hubs=f"127.0.0.1:{port}", code="839-204", ca_sha256=paths["fingerprint"],
        state_dir=state, no_autostart=True,
    )
    thread.join(timeout=5)
    assert result["node_id"] == "node-test"
    assert observed == [b"", b"INFERYARD_PAIR 1\n", b"INFERYARD_CONTROL 1\n"]
    assert (state / "agent_config.json").is_file()
    assert "client_key_pem" not in (state / "agent_config.json").read_text()
    if os.name != "nt":
        assert (state / "client.key").stat().st_mode & 0o777 == 0o600
        assert state.stat().st_mode & 0o777 == 0o700
    else:
        assert (state / "client.key").read_text()
        acl_out = subprocess.run(
            ["icacls", str(state / "client.key")],
            check=True,
            capture_output=True,
            text=True,
            encoding="mbcs",
            errors="replace",
        ).stdout
        assert "(F)" in acl_out
        assert "Everyone" not in acl_out
        assert "BUILTIN\\Users" not in acl_out


def test_pairing_rejection_never_writes_credentials(tmp_path, monkeypatch):
    paths = certificates(tmp_path)
    listener = socket.socket()
    listener.bind(("127.0.0.1", 0))
    listener.listen(2)
    port = listener.getsockname()[1]

    def serve():
        for _ in range(2):
            raw, _ = listener.accept()
            with raw:
                try:
                    with server_context(paths).wrap_socket(raw, server_side=True) as tls:
                        stream = tls.makefile("rb")
                        if optional_line(stream) == b"INFERYARD_PAIR 1\n":
                            stream.readline()
                            response = response_for(paths, "reject_pair")
                            tls.sendall((json.dumps(response) + "\n").encode())
                        try:
                            tls.unwrap()
                        except (OSError, ssl.SSLError):
                            pass
                except (ConnectionError, ssl.SSLError, OSError):
                    pass
        listener.close()

    thread = threading.Thread(target=serve, daemon=True)
    thread.start()
    monkeypatch.setattr("inferyard.node.join.device_snapshot", lambda: {})
    state = tmp_path / "rejected"
    with pytest.raises(PairingError, match="rejected") as caught:
        join(
            hubs=f"127.0.0.1:{port}", code="839204", ca_sha256=paths["fingerprint"],
            state_dir=state, no_autostart=True,
        )
    thread.join(timeout=5)
    assert caught.value.reason == "pair_rejected"
    assert not state.exists()


def test_unrelated_leaf_cannot_send_pair_code_with_public_ca(tmp_path):
    paths = certificates(tmp_path, signed_by_ca=False)
    listener = socket.socket()
    listener.bind(("127.0.0.1", 0))
    listener.listen(2)
    port = listener.getsockname()[1]
    observed = []

    def serve():
        for _ in range(2):
            raw, _ = listener.accept()
            try:
                with server_context(paths).wrap_socket(raw, server_side=True) as tls:
                    line = optional_line(tls.makefile("rb"))
                    if line:
                        observed.append(line)
                        tls.sendall(b'{"ok":false,"decision":"reject_pair"}\n')
                        break
            except ssl.SSLError:
                pass

    thread = threading.Thread(target=serve, daemon=True)
    thread.start()
    try:
        with pytest.raises(PairingError):
            _pair_at(
                f"127.0.0.1:{port}", {"code": "839204"}, paths["fingerprint"], timeout=2
            )
    finally:
        listener.close()
        thread.join(timeout=5)
    assert observed == []


def test_join_verifies_fallback_hub_when_primary_control_dial_fails(tmp_path, monkeypatch):
    paths = certificates(tmp_path)
    pair_listener = socket.socket()
    pair_listener.bind(("127.0.0.1", 0))
    pair_listener.listen(2)
    pair_port = pair_listener.getsockname()[1]

    control_listener = socket.socket()
    control_listener.bind(("127.0.0.1", 0))
    control_listener.listen(1)
    control_port = control_listener.getsockname()[1]

    def serve_pair():
        for _ in range(2):
            raw, _ = pair_listener.accept()
            with raw:
                try:
                    with server_context(paths).wrap_socket(raw, server_side=True) as tls:
                        stream = tls.makefile("rb")
                        if optional_line(stream) == b"INFERYARD_PAIR 1\n":
                            stream.readline()
                            response = response_for(paths, "approve_pair")
                            response["hub_addrs"] = [
                                f"127.0.0.1:{pair_port}",
                                f"127.0.0.1:{control_port}",
                            ]
                            tls.sendall((json.dumps(response) + "\n").encode())
                        try:
                            tls.unwrap()
                        except (OSError, ssl.SSLError):
                            pass
                except (ConnectionError, ssl.SSLError, OSError):
                    pass
        pair_listener.close()

    def serve_control():
        raw, _ = control_listener.accept()
        with raw:
            context = server_context(paths)
            context.verify_mode = ssl.CERT_REQUIRED
            context.load_verify_locations(cafile=str(paths["ca"]))
            with context.wrap_socket(raw, server_side=True) as tls:
                stream = tls.makefile("rb")
                assert optional_line(stream) == b"INFERYARD_CONTROL 1\n"
                assert json.loads(stream.readline())["event"] == "hello"
                assert json.loads(stream.readline())["event"] == "ping"
                tls.sendall(b'{"event":"pong","data":{}}\n')
                try:
                    tls.unwrap()
                except (OSError, ssl.SSLError):
                    pass
        control_listener.close()

    t1 = threading.Thread(target=serve_pair, daemon=True)
    t2 = threading.Thread(target=serve_control, daemon=True)
    t1.start()
    t2.start()
    monkeypatch.setattr("inferyard.node.join.device_snapshot", lambda: {"cpu_model": "test"})
    state = tmp_path / "fallback-state"
    result = join(
        hubs=[f"127.0.0.1:{pair_port}", f"127.0.0.1:{control_port}"],
        code="839204",
        ca_sha256=paths["fingerprint"],
        state_dir=state,
        no_autostart=True,
    )
    t1.join(timeout=5)
    t2.join(timeout=5)
    assert result["node_id"] == "node-test"
    assert (state / "agent_config.json").is_file()


def test_zero_ip_udp_discovery_joins_with_code_only(tmp_path, monkeypatch):
    paths = certificates(tmp_path)
    listener = socket.socket()
    listener.bind(("127.0.0.1", 0))
    listener.listen(3)
    hub_port = listener.getsockname()[1]

    udp_sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    udp_sock.bind(("127.0.0.1", 0))
    udp_port = udp_sock.getsockname()[1]

    def serve_udp():
        udp_sock.settimeout(5)
        try:
            data, client_addr = udp_sock.recvfrom(4096)
            probe = json.loads(data.decode("utf-8"))
            assert probe["magic"] == DISCOVERY_MAGIC
            assert probe["mac"] == discovery_probe_mac("839204", probe["nonce"])
            hub_addrs = [f"127.0.0.1:{hub_port}"]
            offer = {
                "magic": DISCOVERY_MAGIC,
                "nonce": probe["nonce"],
                "hub_port": hub_port,
                "hub_addrs": hub_addrs,
                "ca_sha256": paths["fingerprint"],
                "mac": discovery_offer_mac(
                    "839204", probe["nonce"], paths["fingerprint"], hub_addrs
                ),
            }
            udp_sock.sendto(json.dumps(offer).encode("utf-8"), client_addr)
        finally:
            udp_sock.close()

    def serve_tls():
        for index in range(3):
            raw, _ = listener.accept()
            with raw:
                context = server_context(paths)
                if index == 2:
                    context.verify_mode = ssl.CERT_REQUIRED
                    context.load_verify_locations(cafile=str(paths["ca"]))
                try:
                    with context.wrap_socket(raw, server_side=True) as tls:
                        stream = tls.makefile("rb")
                        line = optional_line(stream)
                        if line == b"INFERYARD_PAIR 1\n":
                            hello = json.loads(stream.readline())
                            assert hello["code"] == "839204"
                            assert hello["source_hint"] == "LAN"
                            response = response_for(paths, "approve_pair")
                            response["hub_addrs"] = [f"127.0.0.1:{hub_port}"]
                            tls.sendall((json.dumps(response) + "\n").encode())
                        elif line == b"INFERYARD_CONTROL 1\n":
                            json.loads(stream.readline())
                            json.loads(stream.readline())
                            tls.sendall(b'{"event":"pong","data":{}}\n')
                        try:
                            tls.unwrap()
                        except (OSError, ssl.SSLError):
                            pass
                except (ConnectionError, ssl.SSLError, OSError):
                    pass
        listener.close()

    udp_thread = threading.Thread(target=serve_udp, daemon=True)
    tls_thread = threading.Thread(target=serve_tls, daemon=True)
    udp_thread.start()
    tls_thread.start()

    monkeypatch.setattr(
        "inferyard.node.discovery.broadcast_targets",
        lambda port=udp_port: [("127.0.0.1", port)],
    )
    monkeypatch.setattr("inferyard.node.join.device_snapshot", lambda: {"cpu_model": "M3 Max"})
    state = tmp_path / "lan-state"
    result = join(code="839-204", state_dir=state, no_autostart=True, discover_port=udp_port)
    udp_thread.join(timeout=5)
    tls_thread.join(timeout=5)
    assert result["node_id"] == "node-test"
    assert result["hub_addrs"] == [f"127.0.0.1:{hub_port}"]


def test_discover_hub_lan_ignores_windows_udp_connreset(monkeypatch):
    from inferyard.node import discovery

    ca_fp = "a" * 64
    hub_addrs = ["192.168.1.115:48860"]
    sent_nonces: list[str] = []

    class FakeUDPSocket:
        def __init__(self) -> None:
            self.calls = 0

        def __enter__(self):
            return self

        def __exit__(self, *args):
            return False

        def setsockopt(self, *args) -> None:
            pass

        def bind(self, addr) -> None:
            pass

        def settimeout(self, timeout) -> None:
            pass

        def sendto(self, data: bytes, addr) -> int:
            payload = json.loads(data.decode("utf-8"))
            sent_nonces.append(payload["nonce"])
            return len(data)

        def recvfrom(self, bufsize: int):
            self.calls += 1
            if self.calls == 1:
                raise ConnectionResetError(10054, "ICMP Port Unreachable from 127.0.0.1")
            nonce = sent_nonces[-1]
            offer = {
                "magic": DISCOVERY_MAGIC,
                "nonce": nonce,
                "hub_port": 48860,
                "hub_addrs": hub_addrs,
                "ca_sha256": ca_fp,
                "mac": discovery_offer_mac("839204", nonce, ca_fp, hub_addrs),
            }
            return json.dumps(offer).encode("utf-8"), ("192.168.1.115", 48860)

    monkeypatch.setattr(discovery.socket, "socket", lambda *a, **kw: FakeUDPSocket())
    found = discovery.discover_hub_lan(
        "839-204",
        timeout=1.0,
        targets=[("192.168.1.255", 48860), ("127.0.0.1", 48860)],
    )
    assert found == (hub_addrs, ca_fp)
    # Must recover within round 1 (2 targets sent) instead of breaking out on 10054 and retrying.
    assert len(sent_nonces) == 2

