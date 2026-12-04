"""First body text per request, aligned across engines (ADR 056).

mlx-lm streams the leading `<think>` tag as text and llama-server parses it away,
so the first output differs by engine. The first non-blank text after that tag is
the same output position on both sides.
"""

THINK_OPEN = "<think>"
THINK_CLOSE = "</think>"


def _after_empty_think(text: str) -> str | None:
    stripped = text.lstrip()
    if not stripped or THINK_OPEN.startswith(stripped):
        return None
    if not stripped.startswith(THINK_OPEN):
        return stripped
    after_open = stripped[len(THINK_OPEN) :].lstrip()
    if not after_open or THINK_CLOSE.startswith(after_open):
        return None
    if after_open.startswith(THINK_CLOSE):
        return after_open[len(THINK_CLOSE) :].lstrip() or None
    return after_open


def _is_tag_only(text: str) -> bool:
    stripped = text.lstrip()
    if not stripped or stripped == THINK_OPEN:
        return True
    return stripped.startswith(THINK_OPEN) and stripped[len(THINK_OPEN) :].strip() in (
        "",
        THINK_CLOSE,
    )


def first_body_times(events):
    """Map request_id to the monotonic_ns of the event that completes the first body text."""
    texts, found, pending = {}, {}, {}
    for event in events:
        key = event.get("request_id")
        if event["event_type"] not in ("content", "reasoning") or key in found:
            continue
        texts[key] = texts.get(key, "") + event["data"]["text"]
        if _after_empty_think(texts[key]) is not None:
            found[key] = event["monotonic_ns"]
            pending.pop(key, None)
        elif key not in pending and not _is_tag_only(texts[key]):
            pending[key] = event["monotonic_ns"]
    for key, ns in pending.items():
        if key not in found and not _is_tag_only(texts[key]):
            found[key] = ns
    return found


def attach_first_body(data, events):
    found = first_body_times(events)
    data["requests"] = [
        {**row, "t_first_body_ns": found.get(row["request_id"])} for row in data["requests"]
    ]
