# `unused.return`

[Back to the checker index](../checkers.md)

Warns when a known non-void return value is discarded.

**Severity**: always a warning. Warnings are labelled in text reports and remain
in JSON `findings`, and they never change the exit code: a run with only these
warnings exits 0. Treat them as review evidence, not a failing gate.

**Languages**: every analyzer.

A known non-void local or resolved imported function result discarded as a
standalone call, a Python or Go `_` assignment, a Rust `let _ = call;` or a
JavaScript `void` expression produces a warning. Unknown external return types are not guessed. Promises,
coroutines, generators and containers remain values even when their payload is
`void` or `None`; Java `Void` and Go empty structs also remain values. TypeScript
and TSX direct generic results, Python imported `Callable[..., R]` contracts and
JavaScript forwarding of an unchanged callback parameter can prove a result; a
callback's declared contract takes precedence over its body.

| Language | Discarded-return rules |
| --- | --- |
| Java | A Java overload family that mixes void and non-void members does not produce a discarded-return warning. |

#### Rust

A declared `-> T` return type proves a result unless it is `()` (including
parenthesized/commented unit spellings) or `!`; a one-element tuple such as
`-> ((),)` or `-> (i32,)` is non-unit and warns when discarded. An unannotated
function or closure proves a result only when a `return` or tail expression in
its own body (without descending into nested functions or closures) is a value
expression: a literal, struct literal, array, tuple, closure, unary/binary
expression of value expressions, parenthesized value, or call resolved via the
shared index to a same-file function with a non-unit return annotation
(including in-file `use` aliases and turbofish calls). Unit values,
identifiers, paths, `if`/`match` expressions, method calls, unannotated or
unresolved callees, cross-file callees, macro invocations and calls inside
macro bodies do not prove a result.

Known limits: `unused.return` inspects only the written return annotation (or
proven value body) without modeling `async`, `#[must_use]` or type-alias
targets—discarding the `Future` of an unannotated `async fn` or a value from an
unannotated `#[must_use]` function is not reported (under-reporting), whereas a
unit return written through a type alias (`type U = (); fn act() -> U`) still
warns when discarded. For `#[cfg]` same-name resolution, macro-name namespaces
and changed-mode selection limits, see
[Shared Rust analysis limits](../checkers.md#shared-rust-analysis-limits).

## Configuration

**Options**: None beyond `enabled` (boolean, default `true`).

Correct:

```json
{
  "checkers": {
    "unused.return": {"enabled": false}
  }
}
```

Incorrect — unknown option, and no severity override exists:

```json
{
  "checkers": {
    "unused.return": {"severity": "error"}
  }
}
```
