"""Public CLI facade with ultra-fast warm daemon fast-path and lazy symbol exports."""

from __future__ import annotations

import os
import sys

TYPE_CHECKING = False
if TYPE_CHECKING:
    import argparse
    from collections.abc import Mapping, Sequence

    from inferyard.application.types import CommandRequest, CommandResult, Handler
    from inferyard.cli.arguments import ArgumentError, Parser
    from inferyard.config.loader import LoadedConfig

__all__ = [
    "ArgumentError",
    "CommandRequest",
    "CommandResult",
    "Handler",
    "LoadedConfig",
    "Parser",
    "default_backend",
    "load_config",
    "main",
    "parser",
    "versions",
]


def __getattr__(name: str):
    if name in ("ArgumentError", "Parser", "parser"):
        from inferyard.cli import arguments

        return getattr(arguments, name)
    if name in ("CommandRequest", "CommandResult", "Handler"):
        from inferyard.application import types

        return getattr(types, name)
    if name == "default_backend":
        from inferyard.application.dispatch import default_backend

        return default_backend
    if name == "versions":
        from inferyard.cli.metadata import versions

        return versions
    if name == "LoadedConfig":
        from inferyard.config.loader import LoadedConfig

        return LoadedConfig
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")


def load_config(path):
    """Load one configuration through the pinned loader, resolved at call time."""
    from inferyard.config.loader import load_config as load

    return load(path)


def _request(args: argparse.Namespace) -> CommandRequest:
    from inferyard.cli.request import build_request

    return build_request(args, config_loader=load_config)


def _inprocess_main(
    argv: Sequence[str] | None = None, *, handlers: Mapping[str, Handler] | None = None
) -> int:
    from inferyard.application.dispatch import default_backend
    from inferyard.cli.arguments import parser
    from inferyard.cli.entrypoint import run

    return run(
        argv,
        handlers=handlers,
        parser_factory=parser,
        request_factory=_request,
        backend=default_backend,
    )


def main(
    argv: Sequence[str] | None = None, *, handlers: Mapping[str, Handler] | None = None
) -> int:
    if (
        argv is None
        and handlers is None
        and os.name != "nt"
        and os.environ.get("INFERYARD_NO_DAEMON") != "1"
        and ("PYTEST_CURRENT_TEST" not in os.environ or os.environ.get("INFERYARD_USE_DAEMON") == "1")
        and len(sys.argv) > 1
    ):
        from inferyard.cli._daemon_client import try_daemon_exec

        daemon_code = try_daemon_exec(sys.argv[1:])
        if daemon_code is not None:
            return daemon_code
    return _inprocess_main(argv, handlers=handlers)
