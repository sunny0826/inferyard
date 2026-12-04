"""Content-bound successful validations scoped to a single live command."""

import hashlib
from contextlib import contextmanager
from contextvars import ContextVar

_validated = ContextVar("validated_documents", default=None)


@contextmanager
def command_validation(*, enabled=True):
    token = _validated.set(set() if enabled else None)
    try:
        yield
    finally:
        _validated.reset(token)


@contextmanager
def ensure_command_validation():
    if _validated.get() is not None:
        yield
        return
    token = _validated.set(set())
    try:
        yield
    finally:
        _validated.reset(token)


_SCALAR_PLAIN_TYPES = (str, int, float, bool, type(None))
_PERSISTENT_PURE_KINDS = ("bundle", "plan", "experiment")
_PERSISTENT_VALIDATED: dict[tuple[str, bytes], None] = {}


def _plain(value):
    t = type(value)
    if t in _SCALAR_PLAIN_TYPES:
        return True
    stack = [value]
    while stack:
        cur = stack.pop()
        ct = type(cur)
        if ct is dict:
            for k, v in cur.items():
                if type(k) is not str:
                    return False
                if type(v) not in _SCALAR_PLAIN_TYPES:
                    stack.append(v)
        elif ct is list:
            for v in cur:
                if type(v) not in _SCALAR_PLAIN_TYPES:
                    stack.append(v)
        else:
            return False
    return True


def validation_key(kind, data):
    cache = _validated.get()
    if cache is None or kind not in ("config", "config_input", "bundle", "plan", "experiment"):
        return None, None
    if not _plain(data):
        return None, None
    key = (kind, hashlib.sha256(repr(data).encode()).digest())
    if kind in _PERSISTENT_PURE_KINDS and key in _PERSISTENT_VALIDATED:
        cache.add(key)
    return cache, key


def record_validated(cache, key) -> None:
    if cache is None or key is None:
        return
    cache.add(key)
    if key[0] in _PERSISTENT_PURE_KINDS:
        _PERSISTENT_VALIDATED.pop(key, None)
        _PERSISTENT_VALIDATED[key] = None
        while len(_PERSISTENT_VALIDATED) > 64:
            _PERSISTENT_VALIDATED.pop(next(iter(_PERSISTENT_VALIDATED)))
