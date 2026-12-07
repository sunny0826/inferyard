# `unused.field`

[Back to the checker index](../checkers.md)

Reports fields without read usage.

**Severity**: error.

**Languages**: every analyzer.

A field needs an actual read: declaration, initialization and subsequent writes
alone do not make it used. Reads associate with the actual declaring type and
instance, so a same-named field on another class is not evidence. Objects passed
to configured third-party libraries, including objects returned by a registered
callback, have all their declared fields treated as consumed; this is not
inferred for unrelated objects or for values arriving from the library. A class
that inherits from a configured library base, such as a `pydantic` model, has its
declared fields treated as consumed rather than reported as write-only. An
unresolved member read or unresolved qualified path (such as `counts.count()` or
`support::value()`) defers same-named field candidates instead of asserting they
are unused.

| Language | Field rules |
| --- | --- |
| Java | Java implicit record fields and accessors are not synthesized into semantic declarations. |

#### Rust

Declared fields are collected from `struct` and `union` definitions; `const`,
`static`, tuple-struct fields and enum-variant fields are not candidates. Every
field of a `#[derive(...)]` item (including single-level
`#[cfg_attr(..., derive(...))]`), every field whose declared type's final path
segment is `PhantomData`, and every named struct-pattern field whose subpattern
is not a bare `_` (omitted `..` fields do not count) is treated as read.
`self.field` reads resolve through the `impl` type, and `Self` annotations
resolve to the `impl` type only when written as bare `Self` or a reference form
(`&Self`, `&mut Self`, `&'a Self`; wrapped forms such as `Option<&Self>` keep
their outer type as written, and bare `Self` in a trait is not resolved). `pub`
fields never read in the selected snapshots remain candidates, as in Go and
Java.

Parameter and return annotations written with a local `type` alias, a
`use … as` rename, or a qualified path not confirmed to a directly declared
type (`struct`, `enum`, `union`, `trait`) through this file's inline `mod`
declarations (including re-exported terminals or terminals matched only by a
same-named `fn`/`const`/`static`/`mod`) carry no type evidence: member reads
through them stay unresolved by member name instead of binding to a same-named
local type. Member reads with unknown receiver types (generics, trait objects,
pattern bindings, or `.name`/`::name` tokens inside macro invocation arguments)
defer same-named fields across Rust files only and never affect other
languages. For single-file/external-submodule (`mod child;`), `#[cfg]`,
`macro_rules!` and changed-mode selection limits, see
[Shared Rust analysis limits](../checkers.md#shared-rust-analysis-limits).

## Configuration

**Options**: None beyond `enabled` (boolean, default `true`).

Correct:

```json
{
  "checkers": {
    "unused.field": {"enabled": false}
  }
}
```

Incorrect — unknown option:

```json
{
  "checkers": {
    "unused.field": {"count_writes": false}
  }
}
```
