"""Secret redaction for persisted evidence, streamed response chunks, and diagnostic text."""

from collections.abc import Sequence
import re

_URL_USERINFO = re.compile(r"([A-Za-z][A-Za-z0-9+.-]*://)([^/\s@'\"]+@)")
_AUTH_HEADER = re.compile(
    r"(?i)\b(Authorization\s*:\s*(?:(?:Bearer|Basic)\s+)?)([^\s,'\";]+)"
)
_BEARER_BASIC = re.compile(r"(?i)\b(Bearer|Basic)(\s+)([^\s,'\";]+)")
_SECRET_FLAG_NAME = re.compile(
    r"(?i)^(?:--[A-Za-z0-9_-]*(?:token|key|secret|password|passwd|auth|credential)"
    r"[A-Za-z0-9_-]*|-hft|-k)$"
)
_SECRET_FLAG = re.compile(
    r"(?i)(?<![\w-])(--[A-Za-z0-9_-]*(?:token|key|secret|password|passwd|auth|credential)"
    r"[A-Za-z0-9_-]*|-hft|-k)"
    r"(=|\s+)"
    r"(?:\"[^\"\n]*\"|'[^'\n]*'|[^\s'\"]+)"
)
_TOKEN_PREFIX = re.compile(
    r"\b(?:sk-[A-Za-z0-9_-]{8,}|hf_[A-Za-z0-9]{8,}|gh[pousr]_[A-Za-z0-9]{8,})\b"
)


def redact_sensitive_text(text: str) -> str:
    if not text:
        return ""
    redacted = _SECRET_FLAG.sub(r"\1\2***", text)
    redacted = _URL_USERINFO.sub(r"\1***@", redacted)
    redacted = _AUTH_HEADER.sub(r"\1***", redacted)
    redacted = _BEARER_BASIC.sub(r"\1\2***", redacted)
    return _TOKEN_PREFIX.sub("***", redacted)


def redact_argv_secrets(text: str, argv: Sequence[str] = ()) -> str:
    if not text:
        return ""
    secrets: set[str] = set()
    attached_tokens: dict[str, str] = {}
    for idx, token in enumerate(argv):
        if token.startswith("-hft") and len(token) > 4 and token[4] != "=":
            attached_tokens[token] = "-hft***"
        elif (
            token.startswith("-k")
            and not token.startswith("--")
            and len(token) > 2
            and token[2] != "="
        ):
            attached_tokens[token] = "-k***"
        elif "=" in token:
            flag, val = token.split("=", 1)
            if _SECRET_FLAG_NAME.match(flag) and val:
                secrets.add(val)
        elif _SECRET_FLAG_NAME.match(token) and idx + 1 < len(argv):
            val = argv[idx + 1]
            if val and not val.startswith("-"):
                secrets.add(val)
    redacted = text
    for raw_tok in sorted(attached_tokens, key=len, reverse=True):
        redacted = redacted.replace(raw_tok, attached_tokens[raw_tok])
    for secret in sorted(secrets, key=len, reverse=True):
        redacted = redacted.replace(secret, "***")
    return redact_sensitive_text(redacted)


def _copy_clean_containers(value):
    """Detach containers even without credentials; tuples still become JSON arrays."""
    if isinstance(value, str):
        return value
    if isinstance(value, (list, tuple)):
        return [_copy_clean_containers(item) for item in value]
    if isinstance(value, dict):
        return {key: _copy_clean_containers(item) for key, item in value.items()}
    return value


class Redactor:
    def __init__(self, secrets=()):
        self.secrets = tuple(sorted({value for value in secrets if value}, key=len, reverse=True))
        self.changed = False

    def text(self, value: str) -> str:
        for secret in self.secrets:
            if secret in value:
                self.changed = True
                value = value.replace(secret, "[REDACTED]")
        return value

    def clean(self, value):
        if not self.secrets:
            return _copy_clean_containers(value)
        return self._clean_with_secrets(value)

    def contains_secret(self, value) -> bool:
        if not self.secrets:
            return False
        return self._clean_with_secrets(value) != value

    def _clean_with_secrets(self, value):
        if isinstance(value, str):
            return self.text(value)
        if isinstance(value, list):
            return [self._clean_with_secrets(item) for item in value]
        if isinstance(value, tuple):
            return [self._clean_with_secrets(item) for item in value]
        if isinstance(value, dict):
            return {self.text(key): self._clean_with_secrets(item) for key, item in value.items()}
        return value

    def stream(self):
        return StreamRedactor(self)


class StreamRedactor:
    """Hold a possible secret prefix until a later chunk disambiguates it."""

    def __init__(self, redactor: Redactor):
        self.redactor = redactor
        self.pending = ""
        self.changed = False
        self.max_secret_length = max(map(len, redactor.secrets), default=0)
        alternatives = "|".join(map(re.escape, redactor.secrets))
        self._complete = re.compile(f"(?P<secret>{alternatives})") if alternatives else None
        self._partial = self._complete
        if self.max_secret_length > 1:
            starts = re.escape("".join(sorted({secret[0] for secret in redactor.secrets})))
            self._partial = re.compile(
                f"(?P<secret>{alternatives})|[{starts}]"
                rf"(?=[\s\S]{{0,{self.max_secret_length - 2}}}\Z)"
            )

    def feed(self, chunk: str, *, final=False) -> str:
        if not self.redactor.secrets:
            return chunk
        text = self.pending + chunk
        self.pending = ""
        result = []
        index = 0
        pattern = self._complete if final else self._partial
        for match in pattern.finditer(text):
            start, end = match.span()
            if match.lastgroup == "secret":
                result.append(text[index:start])
                result.append("[REDACTED]")
                self.changed = self.redactor.changed = True
                index = end
            else:
                suffix = text[start:]
                if any(secret.startswith(suffix) for secret in self.redactor.secrets):
                    result.append(text[index:start])
                    self.pending = suffix
                    return "".join(result)
        result.append(text[index : len(text)])
        return "".join(result)
