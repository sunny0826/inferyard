"""Task cancellation on POSIX loops and the Windows Proactor loop."""

import asyncio
import signal
from weakref import WeakKeyDictionary

_LOOP_STACKS: WeakKeyDictionary[asyncio.AbstractEventLoop, list[tuple[object, object]]] = (
    WeakKeyDictionary()
)


def install_termination_handler():
    loop, task = asyncio.get_running_loop(), asyncio.current_task()
    if task is None:
        return lambda: None
    previous = signal.getsignal(signal.SIGTERM)
    try:
        stack = _LOOP_STACKS.setdefault(loop, [])
        entry = (task.cancel, previous)
        loop.add_signal_handler(signal.SIGTERM, task.cancel)
    except NotImplementedError:
        signal.signal(signal.SIGTERM, lambda *_: loop.call_soon_threadsafe(task.cancel))

        def restore():
            signal.signal(signal.SIGTERM, previous)

    else:
        stack.append(entry)

        def restore():
            if entry in stack:
                stack.remove(entry)
            if stack:
                loop.add_signal_handler(signal.SIGTERM, stack[-1][0])
            else:
                loop.remove_signal_handler(signal.SIGTERM)
                orig = entry[1]
                if getattr(orig, "__name__", None) != "_sighandler_noop":
                    signal.signal(signal.SIGTERM, orig)

    return restore
