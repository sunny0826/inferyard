"""Secret redaction for persisted evidence, streamed response chunks, and diagnostic text."""

from collections.abc import Sequence
import re

_REDACT_SUBS = (
    (
        re.compile(
            r"(?i)(?<![\w-])(--[A-Za-z0-9_-]*(?:token|key|secret|password|passwd|auth|credential)"
            r"[A-Za-z0-9_-]*|-hft|-k)(=|\s+)(?:\"[^\"\n]*\"|'[^'\n]*'|[^\s'\"]+)"
        ),
        r"\1\2***",
    ),
    (re.compile(r"([A-Za-z][A-Za-z0-9+.-]*://)([^/\s@'\"]+@)"), r"\1***@"),
    (re.compile(r"(?i)\b(Authorization\s*:\s*(?:(?:Bearer|Basic)\s+)?)([^\s,'\";]+)"), r"\1***"),
    (re.compile(r"(?i)\b(Bearer|Basic)(\s+)([^\s,'\";]+)"), r"\1\2***"),
    (re.compile(r"\b(?:sk-[A-Za-z0-9_-]{8,}|hf_[A-Za-z0-9]{8,}|gh[pousr]_[A-Za-z0-9]{8,})\b"), "***"),
)
_SECRET_FLAG_NAME = re.compile(
    r"(?i)^(?:--[A-Za-z0-9_-]*(?:token|key|secret|password|passwd|auth|credential)[A-Za-z0-9_-]*|-hft|-k)$"
)


def redact_sensitive_text(text: str) -> str:
    if not text:
        return ""
    for pat, repl in _REDACT_SUBS:
        text = pat.sub(repl, text)
    return text


def redact_argv_secrets(text: str, argv: Sequence[str] = ()) -> str:
    if not text:
        return ""
    secrets: set[str] = set()
    attached: dict[str, str] = {}
    for idx, tok in enumerate(argv):
        if tok.startswith("-hft") and len(tok) > 4 and tok[4] != "=":
            attached[tok] = "-hft***"
        elif tok.startswith("-k") and not tok.startswith("--") and len(tok) > 2 and tok[2] != "=":
            attached[tok] = "-k***"
        elif "=" in tok:
            flag, val = tok.split("=", 1)
            if _SECRET_FLAG_NAME.match(flag) and val:
                secrets.add(val)
        elif _SECRET_FLAG_NAME.match(tok) and idx + 1 < len(argv):
            val = argv[idx + 1]
            if val and not val.startswith("-"):
                secrets.add(val)
    for raw_tok in sorted(attached, key=len, reverse=True):
        text = text.replace(raw_tok, attached[raw_tok])
    for secret in sorted(secrets, key=len, reverse=True):
        text = text.replace(secret, "***")
    return redact_sensitive_text(text)


def _walk_clean(value, transform=None):
    if isinstance(value, str):
        return transform(value) if transform else value
    if isinstance(value, (list, tuple)):
        return [_walk_clean(item, transform) for item in value]
    if isinstance(value, dict):
        return {(transform(k) if transform else k): _walk_clean(v, transform) for k, v in value.items()}
    return value


class Redactor:
    def __init__(self, secrets=()):
        self.secrets = tuple(sorted({v for v in secrets if v}, key=len, reverse=True))
        self.changed = False

    def text(self, value: str) -> str:
        for secret in self.secrets:
            if secret in value:
                self.changed = True
                value = value.replace(secret, "[REDACTED]")
        return value

    def clean(self, value):
        return _walk_clean(value, self.text if self.secrets else None)

    def contains_secret(self, value) -> bool:
        return bool(self.secrets) and _walk_clean(value, self.text) != value

    def stream(self):
        return StreamRedactor(self)


class StreamRedactor:
    """Hold a possible secret prefix until a later chunk disambiguates it."""

    def __init__(self, redactor: Redactor):
        self.redactor, self.pending, self.changed = redactor, "", False
        self.max_secret_length = max(map(len, redactor.secrets), default=0)
        alts = "|".join(map(re.escape, redactor.secrets))
        self._complete = re.compile(f"(?P<secret>{alts})") if alts else None
        self._partial = self._complete
        if self.max_secret_length > 1:
            starts = re.escape("".join(sorted({s[0] for s in redactor.secrets})))
            self._partial = re.compile(
                f"(?P<secret>{alts})|[{starts}](?=[\\s\\S]{{0,{self.max_secret_length - 2}}}\\Z)"
            )

    def feed(self, chunk: str, *, final=False) -> str:
        if not self.redactor.secrets:
            return chunk
        text, self.pending, result, index = self.pending + chunk, "", [], 0
        for match in (self._complete if final else self._partial).finditer(text):
            start, end = match.span()
            if match.lastgroup == "secret":
                result.extend((text[index:start], "[REDACTED]"))
                self.changed = self.redactor.changed = True
                index = end
            else:
                suffix = text[start:]
                if any(s.startswith(suffix) for s in self.redactor.secrets):
                    result.append(text[index:start])
                    self.pending = suffix
                    return "".join(result)
        result.append(text[index:])
        return "".join(result)
