"""JSON output, exit codes and credential-safe error mapping for CLI requests."""

from __future__ import annotations

import argparse
import json
import sys
from collections.abc import Callable, Mapping, Sequence

from inferyard.application.types import CommandRequest, CommandResult, Handler
from inferyard.cli.arguments import ArgumentError, Parser, parser as default_parser
from inferyard.cli.device_output import format_result, presentation_context
from inferyard.contracts.error_reasons import safe_reason
from inferyard.contracts.redaction import redact_argv_secrets, redact_sensitive_text
from inferyard.errors import ContractError, EvidenceError, PreflightError, UnsupportedFormat

_INTERNAL_ERRORS = (
    ArithmeticError, AssertionError, AttributeError, BufferError, EOFError,
    ImportError, LookupError, MemoryError, NameError, RuntimeError,
    StopIteration, SyntaxError, TypeError, ValueError,
)
_FORMAT_ERRORS = (AttributeError, LookupError, RuntimeError, TypeError, ValueError)


def _internal_error_detail(exc: Exception, argv: Sequence[str]) -> str:
    raw = f"{type(exc).__name__}: {exc}" if str(exc) else type(exc).__name__
    redacted = redact_argv_secrets(raw, argv)
    cleaned = " ".join(redacted.splitlines()).strip()
    return cleaned[:297].rstrip() + "..." if len(cleaned) > 300 else cleaned


def _internal_error(exc: Exception, argv: Sequence[str], command: str) -> CommandResult:
    detail = _internal_error_detail(exc, argv)
    print(f"internal tool error: {detail}" if detail else "internal tool error", file=sys.stderr)
    return CommandResult(
        command, "error", limitations=("tool_internal_error",),
        details={"detail": detail} if detail else None,
    )


def _dispatch_direct(args: argparse.Namespace) -> int | None:
    if args.versions or args.schema:
        if args.command:
            raise ArgumentError("metadata options cannot be combined with a command")
        if args.versions:
            from inferyard.cli.metadata import versions

            payload = versions()
        else:
            from inferyard.contracts.schemas import export_schema

            payload = export_schema(args.schema)
        print(json.dumps(payload, ensure_ascii=False, allow_nan=False))
        return 0
    if args.command is None:
        raise ArgumentError("a command is required; use --help")
    if args.command == "mcp":
        from inferyard.mcp.server import serve

        return serve()
    if args.command == "worker":
        from inferyard.cli.worker_server import serve_worker

        return serve_worker(
            stdio=bool(getattr(args, "stdio", False)),
            daemon_sock=getattr(args, "daemon_sock", None),
            idle_timeout=float(getattr(args, "idle_timeout", 180.0)),
        )
    return None


def _execute_command(
    args: argparse.Namespace,
    *,
    handlers: Mapping[str, Handler] | None,
    request_factory: Callable[[argparse.Namespace], CommandRequest],
    backend: Handler,
) -> tuple[int, CommandResult]:
    from inferyard.contracts.validation_cache import ensure_command_validation

    with ensure_command_validation():
        request = request_factory(args)
        handler = (handlers or {}).get(request.command)
        if handler is None:
            handler = backend
        code, result = handler(request)
    if code not in (0, 2, 3, 4, 130) or result.command != request.command:
        raise RuntimeError("invalid backend result")
    return code, result


def _map_preflight_error(exc: PreflightError, command: str) -> tuple[int, CommandResult]:
    if str(exc) == "windows_phase2_live_not_supported":
        print("Windows live experiments are not supported yet", file=sys.stderr)
        limitation = "windows_phase2_live_not_supported"
    else:
        print(
            "preflight blocked; verify configuration, identity and service readiness",
            file=sys.stderr,
        )
        limitation = safe_reason(exc, "preflight_blocked")
    return 2, CommandResult(command, "blocked", limitations=(limitation,))


def _map_domain_error(
    exc: BaseException, argv: Sequence[str], command: str
) -> tuple[int, CommandResult]:
    if isinstance(exc, UnsupportedFormat):
        print("unsupported_format; use the original project for historical data", file=sys.stderr)
        return (
            2,
            CommandResult(
                command,
                "blocked",
                limitations=("unsupported_format",),
                details={
                    "artifact": exc.artifact, "saved_version": exc.saved,
                    "supported_versions": exc.supported,
                },
            ),
        )
    if isinstance(exc, ContractError):
        print(redact_sensitive_text(str(exc)), file=sys.stderr)
        return (
            2,
            CommandResult(
                command, "blocked", limitations=("invalid_input",),
                details={"field": exc.path, "reason": redact_sensitive_text(exc.reason)},
            ),
        )
    if isinstance(exc, ArgumentError):
        raw_reason = getattr(exc, "detail", None) or str(exc)
        print(redact_argv_secrets(str(exc), argv), file=sys.stderr)
        return (
            2,
            CommandResult(
                command, "blocked", limitations=("invalid_input",),
                details={"reason": redact_argv_secrets(raw_reason, argv)},
            ),
        )
    if isinstance(exc, PreflightError):
        return _map_preflight_error(exc, command)
    if isinstance(exc, EvidenceError):
        print("evidence integrity or storage error", file=sys.stderr)
        return (
            4, CommandResult(command, "error", limitations=(safe_reason(exc, "evidence_error"),)),
        )
    if isinstance(exc, OSError):
        print("local input/output error; check file accessibility", file=sys.stderr)
        return 4, CommandResult(command, "error", limitations=("io_error",))
    print("cancelled", file=sys.stderr)
    return 130, CommandResult(command, "interrupted", limitations=("cancelled",))


def _format_cli_output(
    result: CommandResult, output_format: str, argv: Sequence[str], command: str, code: int
) -> tuple[int, str]:
    try:
        return code, format_result(result, output_format)
    except _FORMAT_ERRORS as exc:
        err_code = 2 if command == "progress" else 4
        return err_code, format_result(_internal_error(exc, argv, command), output_format)


def run(
    argv: Sequence[str] | None, *, handlers: Mapping[str, Handler] | None,
    parser_factory: Callable[[], Parser],
    request_factory: Callable[[argparse.Namespace], CommandRequest], backend: Handler,
) -> int:
    argv = list(sys.argv[1:] if argv is None else argv)
    command, output_format = presentation_context(argv)
    try:
        cli_parser = (
            default_parser(argv) if parser_factory is default_parser else parser_factory()
        )
        args = cli_parser.parse_args(argv)
        command = args.command or "unknown"
        output_format = getattr(args, "device_format", "json")
        direct_code = _dispatch_direct(args)
        if direct_code is not None:
            return direct_code
        code, result = _execute_command(
            args, handlers=handlers, request_factory=request_factory, backend=backend
        )
    except (
        UnsupportedFormat, ContractError, ArgumentError, PreflightError,
        EvidenceError, OSError, KeyboardInterrupt,
    ) as exc:
        code, result = _map_domain_error(exc, argv, command)
    except _INTERNAL_ERRORS as exc:
        code, result = 4, _internal_error(exc, argv, command)
    if command == "progress" and code not in (0, 130):
        code = 2
    code, output = _format_cli_output(result, output_format, argv, command, code)
    print(output)
    return code
