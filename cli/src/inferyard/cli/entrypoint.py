"""JSON output, exit codes and credential-safe error mapping for CLI requests."""

import argparse
import json
import sys
from collections.abc import Callable, Mapping, Sequence

from inferyard.application.types import CommandRequest, CommandResult, Handler
from inferyard.cli.arguments import ArgumentError, Parser, parser as default_parser
from inferyard.cli.device_output import format_result, presentation_context
from inferyard.errors import ContractError, EvidenceError, PreflightError, UnsupportedFormat
from inferyard.contracts.error_reasons import safe_reason
from inferyard.contracts.redaction import redact_argv_secrets, redact_sensitive_text


def _internal_error_detail(exc: Exception, argv: Sequence[str]) -> str:
    raw = f"{type(exc).__name__}: {exc}" if str(exc) else type(exc).__name__
    redacted = redact_argv_secrets(raw, argv)
    cleaned = " ".join(redacted.splitlines()).strip()
    if len(cleaned) > 300:
        return cleaned[:297].rstrip() + "..."
    return cleaned


def run(
    argv: Sequence[str] | None,
    *,
    handlers: Mapping[str, Handler] | None,
    parser_factory: Callable[[], Parser],
    request_factory: Callable[[argparse.Namespace], CommandRequest],
    backend: Handler,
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
            # The server owns stdout for the protocol; no trailing result line.
            from inferyard.mcp.server import serve

            return serve()
        if args.command == "worker":
            from inferyard.cli.worker_server import serve_worker

            return serve_worker(
                stdio=bool(getattr(args, "stdio", False)),
                daemon_sock=getattr(args, "daemon_sock", None),
                idle_timeout=float(getattr(args, "idle_timeout", 180.0)),
            )
        from inferyard.contracts.validation_cache import command_validation

        with command_validation(enabled=command in ("run", "resume", "plan", "probe")):
            request = request_factory(args)
            handler = (handlers or {}).get(request.command)
            if handler is None:
                if request.command in ("join", "agent run", "agent install-autostart", "agent uninstall-autostart"):
                    from inferyard.application.dispatcher import execute as node_backend

                    handler = node_backend
                else:
                    handler = backend
            code, result = handler(request)
        if code not in (0, 2, 3, 4, 130) or result.command != request.command:
            raise RuntimeError("invalid backend result")
    except UnsupportedFormat as exc:
        print("unsupported_format; use the original project for historical data", file=sys.stderr)
        code, result = (
            2,
            CommandResult(
                command,
                "blocked",
                limitations=("unsupported_format",),
                details={
                    "artifact": exc.artifact,
                    "saved_version": exc.saved,
                    "supported_versions": exc.supported,
                },
            ),
        )
    except ContractError as exc:
        print(redact_sensitive_text(str(exc)), file=sys.stderr)
        code, result = (
            2,
            CommandResult(
                command,
                "blocked",
                limitations=("invalid_input",),
                details={"field": exc.path, "reason": redact_sensitive_text(exc.reason)},
            ),
        )
    except ArgumentError as exc:
        raw_reason = getattr(exc, "detail", None) or str(exc)
        print(redact_argv_secrets(str(exc), argv), file=sys.stderr)
        code, result = (
            2,
            CommandResult(
                command,
                "blocked",
                limitations=("invalid_input",),
                details={"reason": redact_argv_secrets(raw_reason, argv)},
            ),
        )
    except PreflightError as exc:
        if str(exc) == "windows_phase2_live_not_supported":
            print("Windows live experiments are not supported yet", file=sys.stderr)
            limitation = "windows_phase2_live_not_supported"
        else:
            print(
                "preflight blocked; verify configuration, identity and service readiness",
                file=sys.stderr,
            )
            limitation = safe_reason(exc, "preflight_blocked")
        code, result = 2, CommandResult(command, "blocked", limitations=(limitation,))
    except EvidenceError as exc:
        print("evidence integrity or storage error", file=sys.stderr)
        code, result = (
            4,
            CommandResult(command, "error", limitations=(safe_reason(exc, "evidence_error"),)),
        )
    except OSError:
        print("local input/output error; check file accessibility", file=sys.stderr)
        code, result = 4, CommandResult(command, "error", limitations=("io_error",))
    except KeyboardInterrupt:
        print("cancelled", file=sys.stderr)
        code, result = 130, CommandResult(command, "interrupted", limitations=("cancelled",))
    except Exception as exc:
        detail = _internal_error_detail(exc, argv)
        print(f"internal tool error: {detail}" if detail else "internal tool error", file=sys.stderr)
        code, result = (
            4,
            CommandResult(
                command,
                "error",
                limitations=("tool_internal_error",),
                details={"detail": detail} if detail else None,
            ),
        )
    if command == "progress" and code not in (0, 130):
        code = 2
    try:
        output = format_result(result, output_format)
    except Exception as exc:
        detail = _internal_error_detail(exc, argv)
        print(f"internal tool error: {detail}" if detail else "internal tool error", file=sys.stderr)
        code = 2 if command == "progress" else 4
        output = format_result(
            CommandResult(
                command,
                "error",
                limitations=("tool_internal_error",),
                details={"detail": detail} if detail else None,
            ),
            output_format,
        )
    print(output)
    return code
