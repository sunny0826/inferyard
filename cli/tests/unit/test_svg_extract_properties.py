"""Property-based tests for deterministic SVG extraction and XML comment normalization."""

from __future__ import annotations

from xml.etree import ElementTree

from hypothesis import given, settings, strategies as st

from inferyard.reporting.svg_extract import (
    MAX_SVG_BYTES,
    _sanitize_xml_comments,
    inspect_svg_content,
)

_SETTINGS = settings(max_examples=120, derandomize=True, database=None, deadline=None)

_SAFE_TEXT_ALPHABET = st.characters(
    whitelist_categories=("L", "N", "P", "S", "Zs"),
    blacklist_characters="<>&\"'-`\r\n",
)
_SAFE_TEXT = st.text(_SAFE_TEXT_ALPHABET, min_size=0, max_size=24)
_SAFE_ATTR_VALUE = st.text(
    st.characters(
        whitelist_categories=("L", "N", "Zs"),
        blacklist_characters="<>&\"'\r\n",
    ).map(str),
    min_size=0,
    max_size=20,
).flatmap(lambda base: st.sampled_from(["", "--", "---", " - "]).map(lambda sep: base + sep + base))

_VALID_COMMENT_BODY = (
    st.text(
        st.characters(
            whitelist_categories=("L", "N", "Zs"),
            blacklist_characters="<>&-\r\n",
        ),
        min_size=0,
        max_size=24,
    )
    .flatmap(
        lambda text: st.sampled_from(["", " - ", " a-b "]).map(
            lambda mid: f" {text}{mid}{text} "
        )
    )
    .filter(lambda body: "--" not in body and not body.endswith("-"))
)

_DASHY_COMMENT_BODY = st.builds(
    lambda left, dashes, mid, tail_dashes: f"{left}{dashes}{mid}{tail_dashes}",
    left=_SAFE_TEXT,
    dashes=st.sampled_from(["", "-", "--", "---", "----", "------", "-- --"]),
    mid=_SAFE_TEXT,
    tail_dashes=st.sampled_from(["", "-", "--", "---"]),
).filter(lambda body: "-->" not in body and ("--" in body or body.endswith("-")))


@st.composite
def _valid_svg_document(draw: st.DrawFn) -> str:
    """Build a valid SVG 1.0 document containing comments, attributes with `--`, PIs, and CDATA."""
    width = draw(st.integers(min_value=16, max_value=1600))
    height = draw(st.integers(min_value=16, max_value=1200))
    include_xml_decl = draw(st.booleans())
    include_pi = draw(st.booleans())
    include_cdata = draw(st.booleans())
    attr_val = draw(_SAFE_ATTR_VALUE)
    quote = draw(st.sampled_from(['"', "'"]))
    comment_bodies = draw(st.lists(_VALID_COMMENT_BODY, min_size=0, max_size=3))

    parts: list[str] = []
    if include_xml_decl:
        parts.append('<?xml version="1.0" encoding="UTF-8"?>\n')
    parts.append(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {width} {height}">')
    if include_pi:
        parts.append("<?designer note -- untouched ?>")
    for body in comment_bodies:
        parts.append(f"<!--{body}-->")
    parts.append(f"<rect width={quote}{width}{quote} height={quote}{height}{quote} data-note={quote}{attr_val}{quote}/>")
    if include_cdata:
        parts.append("<style><![CDATA[/* <!-- keep -- untouched --> */ .a { fill: red; }]]></style>")
    parts.append("</svg>")
    return "".join(parts)


@st.composite
def _wrapped_svg_response(draw: st.DrawFn, svg: str) -> str:
    """Wrap an SVG in optional reasoning tags, prose, and mixed-case ```svg fences."""
    think_prefix = ""
    if draw(st.booleans()):
        think_body = draw(_SAFE_TEXT)
        think_prefix = f"<think>{think_body}</think>\n"
    fence_lang = draw(st.sampled_from([None, "svg", "SVG", "Svg", "sVg"]))
    if fence_lang is not None:
        prose_before = draw(_SAFE_TEXT)
        prose_after = draw(_SAFE_TEXT)
        return f"{think_prefix}{prose_before}\n```{fence_lang}\n{svg}\n```\n{prose_after}"
    return f"{think_prefix}{svg}"


@_SETTINGS
@given(svg=_valid_svg_document(), data=st.data())
def test_valid_svg_is_preserved_and_idempotent(svg: str, data: st.DataObject) -> None:
    """Valid SVGs stay byte-unchanged through comment sanitization and extract cleanly."""
    assert _sanitize_xml_comments(svg) == svg
    wrapped = data.draw(_wrapped_svg_response(svg))
    result = inspect_svg_content(wrapped)
    assert result["status"] == "ok"
    extracted = result["svg"]
    assert isinstance(extracted, str)
    assert result["bytes"] == len(extracted.encode("utf-8"))
    # Strict XML parsing succeeds and preserves root tag.
    root = ElementTree.fromstring(extracted.encode("utf-8"))
    assert root.tag == "{http://www.w3.org/2000/svg}svg"
    # CDATA and attribute values survive verbatim.
    if "<![CDATA[" in svg:
        assert "/* <!-- keep -- untouched --> */" in extracted
    # Idempotence: sanitizing or re-inspecting an already-accepted SVG is a fixed point.
    assert _sanitize_xml_comments(extracted) == extracted
    assert inspect_svg_content(extracted) == result


@_SETTINGS
@given(
    svg=_valid_svg_document(),
    bad_comments=st.lists(_DASHY_COMMENT_BODY, min_size=1, max_size=5),
    inject_in_prolog=st.booleans(),
    fence_lang=st.sampled_from([None, "svg", "SVG"]),
)
def test_xml_comments_with_illegal_dashes_always_normalize_to_valid_svg(
    svg: str, bad_comments: list[str], inject_in_prolog: bool, fence_lang: str | None
) -> None:
    """Decorative `--` or trailing `-` inside XML comments always normalize into parseable SVG."""
    injected = "".join(f"<!--{body}-->" for body in bad_comments)
    if inject_in_prolog:
        broken_svg = svg.replace("<svg", f"{injected}<svg", 1)
    else:
        broken_svg = svg.replace("</svg>", f"{injected}</svg>", 1)
    content = f"```{fence_lang}\n{broken_svg}\n```" if fence_lang else broken_svg

    result = inspect_svg_content(content)
    assert result["status"] == "ok"
    normalized = result["svg"]
    assert isinstance(normalized, str)
    assert result["bytes"] == len(normalized.encode("utf-8"))
    # Output must parse cleanly with standard XML parser and sanitize to a fixed point.
    root = ElementTree.fromstring(normalized.encode("utf-8"))
    assert root.tag in ("svg", "{http://www.w3.org/2000/svg}svg")
    assert _sanitize_xml_comments(normalized) == normalized
    if fence_lang is not None:
        assert inspect_svg_content(f"```{fence_lang}\n{normalized}\n```") == result
    re_inspected = inspect_svg_content(normalized)
    assert re_inspected["status"] == "ok"
    assert isinstance(re_inspected["svg"], str)
    assert inspect_svg_content(re_inspected["svg"]) == re_inspected
    if fence_lang is None or not inject_in_prolog:
        assert re_inspected == result


@settings(max_examples=20, derandomize=True, database=None, deadline=None)
@given(
    over_by=st.integers(min_value=1, max_value=2048),
    fenced=st.booleans(),
)
def test_oversized_svg_is_always_rejected_as_too_large(over_by: int, fenced: bool) -> None:
    """SVGs exceeding MAX_SVG_BYTES are always rejected as too_large regardless of fencing."""
    shell = '<svg xmlns="http://www.w3.org/2000/svg"><desc></desc></svg>'
    pad_len = MAX_SVG_BYTES - len(shell.encode("utf-8")) + over_by
    huge_svg = shell.replace("</desc>", ("a" * pad_len) + "</desc>", 1)
    content = f"```svg\n{huge_svg}\n```" if fenced else huge_svg

    result = inspect_svg_content(content)
    assert result["status"] == "too_large"
    assert result["svg"] is None
    assert result["bytes"] == len(huge_svg.encode("utf-8"))


@_SETTINGS
@given(
    svg=_valid_svg_document(),
    decl_kind=st.sampled_from(["DOCTYPE", "doctype", "DocType", "ENTITY", "entity"]),
    in_prolog=st.booleans(),
    fenced=st.booleans(),
)
def test_dtd_and_entity_declarations_are_always_rejected(
    svg: str, decl_kind: str, in_prolog: bool, fenced: bool
) -> None:
    """DTD and ENTITY declarations must never be accepted regardless of casing or placement."""
    decl = f"<!{decl_kind} svg SYSTEM 'x'>"
    if in_prolog:
        poisoned = f"{decl}\n{svg}"
    else:
        poisoned = svg.replace("</svg>", f"{decl}</svg>", 1)
    content = f"```svg\n{poisoned}\n```" if fenced else poisoned

    result = inspect_svg_content(content)
    assert result["status"] != "ok"
    assert result["svg"] is None


_ADVERSARIAL_FRAGMENT = st.one_of(
    st.sampled_from(
        [
            "<svg>",
            "</svg>",
            "<svg/>",
            "<!--",
            "-->",
            "--",
            "---",
            "<![CDATA[",
            "]]>",
            "<?xml",
            "?>",
            "<think>",
            "</think>",
            "```svg\n",
            "```SVG\n",
            "\n```\n",
            "<!DOCTYPE svg>",
            'data="--"',
            "<g>",
            "</g>",
        ]
    ),
    st.text(min_size=0, max_size=12),
)


@_SETTINGS
@given(fragments=st.lists(_ADVERSARIAL_FRAGMENT, min_size=0, max_size=16))
def test_inspect_svg_never_crashes_and_obeys_output_contract(fragments: list[str]) -> None:
    """Arbitrary/adversarial markup never raises and always satisfies output invariants."""
    text = "".join(fragments)
    result = inspect_svg_content(text)
    status = result["status"]
    assert status in ("ok", "not_found", "malformed", "too_large")
    if status == "ok":
        svg = result["svg"]
        assert isinstance(svg, str)
        raw = svg.encode("utf-8")
        assert 0 < len(raw) <= MAX_SVG_BYTES
        assert result["bytes"] == len(raw)
        root = ElementTree.fromstring(raw)
        assert root.tag in ("svg", "{http://www.w3.org/2000/svg}svg")
        assert _sanitize_xml_comments(svg) == svg
        re_inspected = inspect_svg_content(svg)
        assert re_inspected["status"] == "ok"
        assert isinstance(re_inspected["svg"], str)
        assert inspect_svg_content(re_inspected["svg"]) == re_inspected
    else:
        assert result["svg"] is None
        size = result["bytes"]
        assert isinstance(size, int) and size >= 0
        if status == "not_found":
            assert size == 0
        elif status == "too_large":
            assert size > MAX_SVG_BYTES
