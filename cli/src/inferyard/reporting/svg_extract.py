"""Deterministic SVG extraction and validation for Studio report display."""

import re
from xml.etree import ElementTree

MAX_SVG_BYTES = 512 * 1024
_THINK_TOKEN = re.compile(r"<!--|(?-i:<!\[CDATA\[)|<think(?:\s[^>]*)?>|</think\s*>", re.I)
_FENCE = re.compile(r"^[ \t]*```svg[ \t]*\r?\n(.*?)^[ \t]*```[ \t]*\r?$", re.M | re.S | re.I)
_COMMENT_DASH_RUN = re.compile(r"-{2,}")
_DOC_START = re.compile(r"^[ \t]*<[?!A-Za-z]", re.M)
_SVG_OPEN = re.compile(r"<svg(?=[\s>/])")
_SVG_CLOSE = re.compile(r"</svg\s*>")
_FORBIDDEN_DECLARATION = re.compile(r"<!\s*(?:DOCTYPE|ENTITY)\b", re.I)
_LEADING_PROLOG = re.compile(r"(?:\s+|<\?.*?\?>|<!--.*?-->)+", re.S)
_XML_DECL = re.compile(r"<\?xml\b.*?\?>", re.S)
_PREFIX_DECL = re.compile(r"<\?xml\b|<!\s*(?:DOCTYPE|ENTITY)\b", re.I)
_OPEN_TAG = re.compile(r"<([A-Za-z][A-Za-z0-9:_-]*)(?=[\s>/])")
_CLOSE_TAG = re.compile(r"</([A-Za-z][A-Za-z0-9:_-]*)\s*>")
_DELIMITED = (("<!--", "-->"), ("<![CDATA[", "]]>"))


def _match_delimited(text: str, pos: int) -> tuple[str, int] | None:
    for opener, closer in _DELIMITED:
        if text.startswith(opener, pos):
            close = text.find(closer, pos + len(opener))
            return opener, (-1 if close < 0 else close + len(closer))
    return None


def _strip_reasoning(content: str) -> str:
    """Drop nested or unclosed <think> blocks while preserving XML comments and CDATA."""
    out, pos, depth, length = [], 0, 0, len(content)
    while pos < length:
        if (match := _THINK_TOKEN.search(content, pos)) is None:
            if depth == 0:
                out.append(content[pos:])
            break
        start, end = match.span()
        token = match.group(0)
        if depth == 0 and start > pos:
            out.append(content[pos:start])
        if token in ("<!--", "<![CDATA["):
            close = content.find("-->" if token == "<!--" else "]]>", end)
            tail = length if close < 0 else close + 3
            if depth == 0:
                out.append(content[start:tail])
            pos = tail
        elif token[:2].lower() == "</":
            if depth > 0:
                depth -= 1
            else:
                out.append(token)
            pos = end
        else:
            depth += not token.rstrip().endswith("/>")
            pos = end
    return "".join(out)


def _find_tag_end(text: str, pos: int) -> int:
    quote, length = "", len(text)
    while pos < length:
        ch = text[pos]
        if quote:
            quote = "" if ch == quote else quote
        elif ch in ("'", '"'):
            quote = ch
        elif ch == ">":
            return pos
        pos += 1
    return -1


def _extract_balanced_svg(text: str, start: int) -> str | None:
    pos, depth, length = start, 0, len(text)
    while pos < length:
        if (delim := _match_delimited(text, pos)) is not None:
            if delim[1] < 0:
                return None
            pos = delim[1]
        elif _SVG_OPEN.match(text, pos):
            if (end := _find_tag_end(text, pos + 4)) < 0:
                return None
            if text[pos:end].rstrip().endswith("/"):
                if depth == 0:
                    return text[start : end + 1]
            else:
                depth += 1
            pos = end + 1
        elif close_match := _SVG_CLOSE.match(text, pos):
            depth -= 1
            pos = close_match.end()
            if depth == 0:
                return text[start:pos]
        elif (next_lt := text.find("<", pos + 1)) >= 0:
            pos = next_lt
        else:
            return None
    return None


def _rewind_doc_start(cleaned: str, start: int) -> int:
    """Keep leading declarations, unclosed comments, or still-open outer tags before start."""
    prefix, tail, earliest, chain_start = cleaned[:start], cleaned[start:], start, None
    open_stack: list[tuple[str, int]] = []
    pos, length = 0, len(prefix)
    while pos < length:
        if prefix[pos].isspace():
            pos += 1
        elif prefix.startswith("<!--", pos):
            chain_start = pos if chain_start is None else chain_start
            if (close := prefix.find("-->", pos + 4)) < 0:
                earliest = min(earliest, pos)
                break
            pos = close + 3
        elif prefix.startswith("<?", pos) and (close := prefix.find("?>", pos + 2)) >= 0:
            chain_start = pos if chain_start is None else chain_start
            if _PREFIX_DECL.match(prefix, pos):
                earliest = min(earliest, pos)
            pos = close + 2
        elif _PREFIX_DECL.match(prefix, pos) and (end := _find_tag_end(prefix, pos + 2)) >= 0:
            chain_start, earliest, pos = (pos if chain_start is None else chain_start), min(earliest, pos), end + 1
        elif (close_match := _CLOSE_TAG.match(prefix, pos)) is not None:
            chain_start = pos if chain_start is None else chain_start
            name = close_match.group(1)
            for idx in range(len(open_stack) - 1, -1, -1):
                if open_stack[idx][0] == name:
                    del open_stack[idx:]
                    break
            pos = close_match.end()
        elif (open_match := _OPEN_TAG.match(prefix, pos)) is not None and (end := _find_tag_end(prefix, open_match.end())) >= 0:
            chain_start = pos if chain_start is None else chain_start
            if not prefix[pos:end].rstrip().endswith("/"):
                open_stack.append((open_match.group(1), pos))
            pos = end + 1
        else:
            chain_start = None
            if (next_lt := prefix.find("<", pos + 1)) < 0:
                break
            pos = next_lt
    for tag_name, tag_pos in open_stack:
        if (chain_start is not None and tag_pos >= chain_start) or (tag_name != "svg" and re.search(rf"</{re.escape(tag_name)}\s*>", tail)):
            earliest = min(earliest, tag_pos)
    return earliest


def extract_svg(content: str | None) -> str | None:
    if not content:
        return None
    cleaned = _strip_reasoning(content)
    if fence := _FENCE.search(cleaned):
        return fence.group(1).strip() or None
    if (doc_match := _DOC_START.search(cleaned)) is None:
        return None
    doc = cleaned[_rewind_doc_start(cleaned, doc_match.start()) :].strip()
    if _SVG_OPEN.search(doc) is None:
        return None
    prolog = _LEADING_PROLOG.match(doc)
    first_tag = prolog.end() if prolog else 0
    if _FORBIDDEN_DECLARATION.search(doc[:first_tag]) or not _SVG_OPEN.match(doc, first_tag):
        return doc
    if (balanced := _extract_balanced_svg(doc, first_tag)) is None:
        return doc
    return doc[:first_tag] + balanced if _XML_DECL.search(doc[:first_tag]) else balanced


class _NoDTD(ElementTree.TreeBuilder):
    def doctype(self, name, pubid, system):
        raise ValueError("DTD is prohibited")


def _sanitize_xml_comments(svg: str) -> str:
    if "<!--" not in svg:
        return svg
    out, pos, length, changed = [], 0, len(svg), False
    while pos < length:
        if svg.startswith("<![CDATA[", pos) or svg.startswith("<?", pos):
            closer = "]]>" if svg.startswith("<![CDATA[", pos) else "?>"
            offset = 9 if closer == "]]>" else 2
            if (close := svg.find(closer, pos + offset)) < 0:
                out.append(svg[pos:])
                break
            out.append(svg[pos : close + len(closer)])
            pos = close + len(closer)
        elif svg.startswith("<!--", pos):
            if (close := svg.find("-->", pos + 4)) < 0:
                out.append(svg[pos:])
                break
            body = svg[pos + 4 : close]
            san = _COMMENT_DASH_RUN.sub("-", body)
            if san.endswith("-"):
                san += " "
            changed |= san != body
            out.append(f"<!--{san}-->")
            pos = close + 3
        elif svg[pos] == "<" and pos + 1 < length and svg[pos + 1] not in ("!", "?"):
            if (end := _find_tag_end(svg, pos + 1)) < 0:
                out.append(svg[pos:])
                break
            out.append(svg[pos : end + 1])
            pos = end + 1
        elif (next_lt := svg.find("<", pos + 1)) >= 0:
            out.append(svg[pos:next_lt])
            pos = next_lt
        else:
            out.append(svg[pos:])
            break
    return "".join(out) if changed else svg


def inspect_svg_content(content: str | None) -> dict[str, str | int | None]:
    if (cand := extract_svg(content)) is None:
        return {"status": "not_found", "svg": None, "bytes": 0}
    raw_size = len(cand.encode("utf-8"))
    if raw_size > MAX_SVG_BYTES:
        return {"status": "too_large", "svg": None, "bytes": raw_size}
    if _FORBIDDEN_DECLARATION.search(cand):
        return {"status": "malformed", "svg": None, "bytes": raw_size}
    norm = _sanitize_xml_comments(cand)
    raw_bytes = norm.encode("utf-8")
    if len(raw_bytes) > MAX_SVG_BYTES:
        return {"status": "too_large", "svg": None, "bytes": len(raw_bytes)}
    try:
        if _FORBIDDEN_DECLARATION.search(norm):
            raise ValueError("DTD/ENTITY is prohibited")
        root = ElementTree.fromstring(raw_bytes, parser=ElementTree.XMLParser(target=_NoDTD()))
        if root.tag not in ("svg", "{http://www.w3.org/2000/svg}svg"):
            raise ValueError("SVG root required")
    except (ElementTree.ParseError, ValueError, LookupError):
        return {"status": "malformed", "svg": None, "bytes": len(raw_bytes)}
    return {"status": "ok", "svg": norm, "bytes": len(raw_bytes)}
