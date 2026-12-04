"""Dispatch unattended matrix runs; the live backend loads only for actual execution."""

from __future__ import annotations

import asyncio
import os
import sys

from inferyard.application.types import CommandRequest, CommandResult


def _export(state_dir):
    def export(run_paths: list[str], out) -> str:
        from inferyard.node.report_export import export_report

        return export_report(state_dir=state_dir, run_paths=run_paths, out=str(out))["path"]

    return export


def _cancel_on_sigterm():
    """Route SIGTERM through task cancellation so owned services are always stopped."""
    if os.name == "nt":
        return lambda: None
    from inferyard.runtime.signals import install_termination_handler

    return install_termination_handler()


async def _run(request: CommandRequest):
    from inferyard.matrix.runner import NODE_STATE, MatrixDeps, run_matrix
    from inferyard.matrix.trial import NodeTrialExecutor

    restore_signal = _cancel_on_sigterm()
    state_dir = request.out / NODE_STATE
    state_dir.mkdir(parents=True, exist_ok=True)
    executor = NodeTrialExecutor(state_dir)
    try:
        await executor.open()
        return await run_matrix(
            request.matrix_plan, request.out, MatrixDeps(executor, _export(state_dir))
        )
    finally:
        try:
            await executor.close()
        finally:
            restore_signal()


def execute(request: CommandRequest) -> tuple[int, CommandResult]:
    from inferyard.matrix.runner import (
        START_TOKEN_ENV,
        STARTED_MARKER,
        MatrixBlocked,
        acquire_output_lock,
    )

    if request.command != "matrix run":
        raise ValueError("unsupported matrix command")
    lock_fd = None
    try:
        # A duplicate dispatch to the same --out exits here, before touching any service.
        lock_fd = acquire_output_lock(request.out, wait=1.0)
        token = os.environ.get(START_TOKEN_ENV, "-")
        print(f"{STARTED_MARKER} token={token} pid={os.getpid()}", file=sys.stderr, flush=True)
        code, summary = asyncio.run(_run(request))
    except MatrixBlocked as exc:
        print(f"matrix blocked: {exc.reason}", file=sys.stderr)
        return 2, CommandResult(request.command, "blocked", limitations=(exc.reason,))
    except asyncio.CancelledError:
        raise KeyboardInterrupt from None
    finally:
        if lock_fd is not None:
            os.close(lock_fd)
    limitations = tuple(
        reason for reason in (summary["blocked_reason"],) if reason is not None
    )
    return code, CommandResult(
        request.command,
        summary["status"],
        "complete" if summary["status"] == "complete" else "incomplete",
        evidence_dir=str(request.out),
        limitations=limitations,
        details={
            "summary": str(request.out / "matrix-summary.json"),
            "studio_report": summary["studio_report"],
            "trials": {
                status: sum(1 for trial in summary["trials"] if trial["status"] == status)
                for status in ("done", "failed", "smoke_blocked", "pending")
            },
        },
    )
