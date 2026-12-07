"""Task cancellation on POSIX loops and the Windows Proactor loop."""

from __future__ import annotations

import asyncio
from dataclasses import dataclass
import signal
from typing import Any
from weakref import WeakKeyDictionary


@dataclass
class _LoopSignals:
    original: Any
    entries: list[tuple[object, Any]]


_LOOP_STACKS: WeakKeyDictionary[asyncio.AbstractEventLoop, _LoopSignals] = WeakKeyDictionary()


def install_termination_handler():
    loop, task = asyncio.get_running_loop(), asyncio.current_task()
    if task is None:
        return lambda: None
    previous = signal.getsignal(signal.SIGTERM)
    try:
        state = _LOOP_STACKS.get(loop)
        entry = (object(), task.cancel)
        loop.add_signal_handler(signal.SIGTERM, task.cancel)
    except NotImplementedError:
        signal.signal(signal.SIGTERM, lambda *_: loop.call_soon_threadsafe(task.cancel))

        def restore():
            signal.signal(signal.SIGTERM, previous)

    else:
        if state is None:
            state = _LoopSignals(original=previous, entries=[])
            _LOOP_STACKS[loop] = state
        state.entries.append(entry)

        def restore():
            current = _LOOP_STACKS.get(loop)
            if current is None or entry not in current.entries:
                return
            current.entries.remove(entry)
            if current.entries:
                loop.add_signal_handler(signal.SIGTERM, current.entries[-1][1])
            else:
                _LOOP_STACKS.pop(loop, None)
                loop.remove_signal_handler(signal.SIGTERM)
                orig = current.original
                if getattr(orig, "__name__", None) != "_sighandler_noop":
                    signal.signal(signal.SIGTERM, orig)

    return restore
