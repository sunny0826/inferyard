"""Zero-overhead live lifecycle event hooks for Studio WorkerPool and subprocess streaming."""

from __future__ import annotations

import json
import os
import sys
from collections.abc import Callable, Generator
from contextlib import contextmanager
from contextvars import ContextVar
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from inferyard.contracts.json_digest import JSONRecord

EVENT_STDERR_PREFIX = "\x1eINFERYARD_EVENT:"

_EVENT_SINK: ContextVar[Callable[[JSONRecord], None] | None] = ContextVar(
    "inferyard_live_event_sink", default=None
)
_IN_WORKER: ContextVar[bool] = ContextVar("inferyard_in_worker", default=False)


@contextmanager
def live_event_sink(
    callback: Callable[[JSONRecord], None] | None, *, worker_mode: bool = False
) -> Generator[None]:
    tok_sink = _EVENT_SINK.set(callback)
    tok_worker = _IN_WORKER.set(worker_mode)
    try:
        yield
    finally:
        _EVENT_SINK.reset(tok_sink)
        _IN_WORKER.reset(tok_worker)


def emit_live_event(payload: dict) -> None:
    sink = _EVENT_SINK.get()
    if sink is not None:
        sink(payload)
        return
    if _IN_WORKER.get():
        return
    if os.environ.get("INFERYARD_STDERR_EVENTS") == "1":
        encoded = json.dumps(payload, ensure_ascii=False, allow_nan=False, separators=(",", ":"))
        sys.stderr.write(f"{EVENT_STDERR_PREFIX}{encoded}\n")
        sys.stderr.flush()
