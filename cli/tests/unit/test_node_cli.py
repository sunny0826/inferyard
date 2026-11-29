import json

from inferyard.cli import main
from inferyard.node.join import PairingError


def test_join_rejection_has_exit_two_and_stable_limitation(capsys, monkeypatch):
    def rejected(**kwargs):
        assert kwargs["code"] == "839204"
        raise PairingError("pair_rejected")

    monkeypatch.setattr("inferyard.node.join.join", rejected)
    code = main(
        [
            "join", "--hub", "127.0.0.1:48860", "--code", "839-204",
            "--ca-sha256", "ab" * 32, "--state-dir", "unused", "--no-autostart", "--json",
        ]
    )
    result = json.loads(capsys.readouterr().out)
    assert code == 2
    assert result["status"] == "blocked"
    assert result["limitations"] == ["pair_rejected"]


def test_join_rejects_malformed_code_without_loading_backend(capsys):
    code = main(
        ["join", "--hub", "127.0.0.1:48860", "--code", "12", "--ca-sha256", "ab" * 32]
    )
    result = json.loads(capsys.readouterr().out)
    assert code == 2
    assert result["limitations"] == ["invalid_input"]


def test_join_accepts_positional_zero_ip_code(capsys, monkeypatch):
    captured = {}

    def paired(**kwargs):
        captured.update(kwargs)
        return {"node_id": "node-lan", "state_dir": "unused", "hub_addrs": ["192.168.1.25:48860"]}

    monkeypatch.setattr("inferyard.node.join.join", paired)
    code = main(["join", "839-204", "--no-autostart"])
    result = json.loads(capsys.readouterr().out)
    assert code == 0
    assert result["status"] == "paired"
    assert captured["code"] == "839204"
    assert captured["hubs"] == ()
    assert captured["ca_sha256"] == ""


def test_join_requires_code_and_rejects_conflicting_codes(capsys):
    missing = main(["join"])
    assert missing == 2
    assert json.loads(capsys.readouterr().out)["limitations"] == ["invalid_input"]

    conflict = main(["join", "839-204", "--code", "111-222"])
    assert conflict == 2
    assert json.loads(capsys.readouterr().out)["limitations"] == ["invalid_input"]
