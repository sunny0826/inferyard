from __future__ import annotations

import os
from pathlib import Path

import pytest

from inferyard.application import service_discovery
from inferyard.application.types import CommandRequest
from inferyard.platforms import service_discovery as platform_discovery
from tests.factories import FakeHTTPClient, FakeHTTPResponse


@pytest.mark.parametrize(
    ("process_name", "executable", "expected"),
    [
        ("magpie", None, True),
        ("Magpie", None, True),
        ("magpie.exe", None, True),
        ("Magpie.EXE", None, True),
        ("magpie-bun", None, True),
        ("magpie-bun.exe", None, True),
        ("magpie_helper", None, True),
        ("Magpie Helper", None, True),
        ("bun", "/Applications/magpie.app/Contents/Resources/bun", True),
        ("bun", "/Users/dev/.cache/magpie/bun/1.4.5/bun", True),
        ("node", "/Users/dev/Library/Application Support/Magpie/host/node", True),
        ("bun.exe", r"C:\Users\dev\.cache\magpie\bun\1.4.5\bun.exe", True),
        ("llama-server", "/Users/magpie/bin/llama-server", False),
        ("ollama", "/opt/homebrew/bin/ollama", False),
        ("LM Studio", "/Applications/LM Studio.app/Contents/MacOS/LM Studio", False),
        (None, None, False),
    ],
)
def test_is_excluded_local_service(
    process_name: str | None, executable: str | None, expected: bool
) -> None:
    assert service_discovery.is_excluded_local_service(process_name, executable) is expected


def test_execute_excludes_magpie_without_probing_or_leaking_executable(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    probed_urls: list[str] = []

    class _RecordingClient(FakeHTTPClient):
        def stream(self, _method: str, url: str, *, headers=None):
            probed_urls.append(url)
            if url.endswith("/health"):
                return FakeHTTPResponse({"status": "ok"})
            return FakeHTTPResponse({"data": [{"id": "qwen3-8b"}]})

    monkeypatch.setattr(
        service_discovery,
        "collect_listeners",
        lambda: (
            [
                {
                    "pid": 100,
                    "process_name": "magpie",
                    "process_start_ticks": 1001,
                    "listeners": [("127.0.0.1", 3425)],
                    "executable": "/Applications/magpie.app/Contents/MacOS/magpie",
                },
                {
                    "pid": 101,
                    "process_name": "magpie-bun",
                    "process_start_ticks": 1002,
                    "listeners": [("127.0.0.1", 3488)],
                    "executable": "/Users/dev/.cache/magpie/bun/1.4.5/magpie-bun",
                },
                {
                    "pid": 102,
                    "process_name": "bun",
                    "process_start_ticks": 1003,
                    "listeners": [("127.0.0.1", 3499)],
                    "executable": "/Applications/magpie.app/Contents/Resources/bun",
                },
                {
                    "pid": 200,
                    "process_name": "llama-server",
                    "process_start_ticks": 2001,
                    "listeners": [("127.0.0.1", 48857)],
                    "executable": "/Users/magpie/bin/llama-server",
                },
            ],
            set(),
        ),
    )
    monkeypatch.setattr(service_discovery.httpx, "Client", lambda **_kwargs: _RecordingClient({}))

    exit_code, result = service_discovery.execute(CommandRequest(command="service discover"))

    assert exit_code == 0
    assert result.status == "discovered"
    assert result.details is not None
    services = result.details["services"]
    assert isinstance(services, list) and len(services) == 1
    svc = services[0]
    assert svc["pid"] == 200
    assert svc["process_name"] == "llama-server"
    assert "executable" not in svc
    assert probed_urls == [
        "http://127.0.0.1:48857/health",
        "http://127.0.0.1:48857/v1/models",
    ]


def test_execute_preserves_ambiguous_listener_when_port_shared_with_magpie(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    class _DiscoveryClient(FakeHTTPClient):
        def stream(self, _method: str, url: str, *, headers=None):
            if url.endswith("/health"):
                return FakeHTTPResponse({"status": "ok"})
            return FakeHTTPResponse({"data": [{"id": "local-model"}]})

    monkeypatch.setattr(
        service_discovery,
        "collect_listeners",
        lambda: (
            [
                {
                    "pid": 10,
                    "process_name": "magpie",
                    "process_start_ticks": 100,
                    "listeners": [("127.0.0.1", 8080)],
                },
                {
                    "pid": 20,
                    "process_name": "llama-server",
                    "process_start_ticks": 200,
                    "listeners": [("127.0.0.1", 8080)],
                },
            ],
            set(),
        ),
    )
    monkeypatch.setattr(service_discovery.httpx, "Client", lambda **_kwargs: _DiscoveryClient({}))

    exit_code, result = service_discovery.execute(CommandRequest(command="service discover"))

    assert exit_code == 0
    assert result.details is not None
    services = result.details["services"]
    assert len(services) == 1
    assert services[0]["pid"] == 20
    assert services[0]["endpoints"][0]["ambiguous_listener"] is True


def test_execute_returns_empty_without_creating_http_client_when_only_magpie_listens(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    def _unexpected_client(**_kwargs):
        raise AssertionError("httpx.Client should not be created when all listeners are excluded")

    monkeypatch.setattr(
        service_discovery,
        "collect_listeners",
        lambda: (
            [
                {
                    "pid": 10,
                    "process_name": "magpie",
                    "process_start_ticks": 100,
                    "listeners": [("127.0.0.1", 3425)],
                }
            ],
            set(),
        ),
    )
    monkeypatch.setattr(service_discovery.httpx, "Client", _unexpected_client)

    exit_code, result = service_discovery.execute(CommandRequest(command="service discover"))

    assert exit_code == 0
    assert result.details == {"services": [], "model_requests_sent": 0}


@pytest.mark.skipif(os.name == "nt", reason="POSIX symlinks required for synthetic /proc")
def test_linux_listeners_records_executable_and_keeps_magpie_socket_owned(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    net_dir = tmp_path / "net"
    net_dir.mkdir()
    # 0100007F == 127.0.0.1; 0D61 == 3425; BED9 == 48857; 0A == LISTEN
    (net_dir / "tcp").write_text(
        "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
        "   0: 0100007F:0D61 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 9001\n"
        "   1: 0100007F:BED9 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 9002\n",
        encoding="utf-8",
    )
    for pid, inode, exe in (
        ("111", "9001", "/opt/magpie/magpie"),
        ("222", "9002", "/usr/local/bin/llama-server"),
    ):
        fd_dir = tmp_path / pid / "fd"
        fd_dir.mkdir(parents=True)
        os.symlink(f"socket:[{inode}]", fd_dir / "3")
        os.symlink(exe, tmp_path / pid / "exe")

    monkeypatch.setattr(platform_discovery.identity, "process_start_ticks", lambda pid, _root=None: pid * 10)

    processes, limitations = platform_discovery.linux_listeners(tmp_path)

    assert limitations == set()
    by_pid = {p["pid"]: p for p in processes}
    assert by_pid[111]["process_name"] == "magpie"
    assert by_pid[111]["executable"] == "/opt/magpie/magpie"
    assert by_pid[222]["process_name"] == "llama-server"
    assert by_pid[222]["executable"] == "/usr/local/bin/llama-server"
