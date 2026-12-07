import hashlib
import os
import shutil
import ssl
import subprocess

import pytest

from inferyard.node.tls import der_from_pem, spki_sha256, verify_spki_pin


def _certificate(tmp_path):
    if shutil.which("openssl") is None:
        msg = "openssl is required for the certificate fixture"
        if os.environ.get("CI") or os.environ.get("GITHUB_ACTIONS"):
            pytest.fail(msg)
        pytest.skip(msg)
    key = tmp_path / "ca.key"
    cert = tmp_path / "ca.pem"
    subprocess.run(
        [
            "openssl",
            "req",
            "-x509",
            "-newkey",
            "rsa:2048",
            "-nodes",
            "-keyout",
            str(key),
            "-out",
            str(cert),
            "-subj",
            "/CN=InferYard Test CA",
            "-days",
            "1",
        ],
        check=True,
        capture_output=True,
    )
    der = tmp_path / "ca.der"
    subprocess.run(
        ["openssl", "x509", "-in", str(cert), "-outform", "DER", "-out", str(der)],
        check=True,
        capture_output=True,
    )
    return cert, der.read_bytes()


def test_spki_fingerprint_matches_openssl_and_pinning(tmp_path):
    cert, der = _certificate(tmp_path)
    subprocess.run(
        ["openssl", "x509", "-in", str(cert), "-pubkey", "-noout"], check=True, capture_output=True
    )
    fingerprint = spki_sha256(der)
    assert fingerprint == spki_sha256(der_from_pem(cert.read_text()))
    assert len(fingerprint) == 64
    assert verify_spki_pin([der], fingerprint.upper()) == fingerprint
    with pytest.raises(ssl.SSLError):
        verify_spki_pin([der], "0" * 64)
    assert hashlib.sha256(der).hexdigest() != fingerprint


def test_missing_openssl_fails_fast_in_ci_and_skips_locally(tmp_path, monkeypatch):
    monkeypatch.setattr(shutil, "which", lambda _name: None)
    monkeypatch.delenv("CI", raising=False)
    monkeypatch.delenv("GITHUB_ACTIONS", raising=False)
    with pytest.raises(pytest.skip.Exception):
        _certificate(tmp_path)

    monkeypatch.setenv("CI", "true")
    with pytest.raises(pytest.fail.Exception):
        _certificate(tmp_path)
