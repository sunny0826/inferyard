# `unused.parameter`

[Back to the checker index](../checkers.md)

Reports declared parameters without resolved read usage.

**Severity**: error.

**Languages**: every analyzer.

Python `self`/`cls`, JavaScript `this`, Go receivers, Rust `self` receivers, blank
`_` bindings and Rust names prefixed with `_` (`_unused`) are not candidates.
Positional arguments match by position, keyword-only arguments by name, and
variadic slots separately. Methods linked by resolved inheritance share
parameter-use evidence: a read in any implementation makes the corresponding
parameter used throughout its override family, including base and sibling
implementations and imported bases; extra arguments and parameters unread
throughout the family remain findings, and unrelated same-named methods do not
gain the exemption. Structural interface relationships without resolved
inheritance still need review. Required signature constraints should be explained
rather than fixed by deleting a parameter.

#### TypeScript

TypeScript constructor parameters marked `public`, `protected`, `private` or
`readonly` can declare instance properties, and resolved reads of those
properties count as usage of the exact constructor parameter declaration.
Initialization and writes alone remain insufficient, and ordinary parameters or
unrelated declarations with the same name remain reportable.

#### Java

For Java, resolved `extends` and `implements` contracts link an override family,
and parameter matching stays name/slot based without proving Java signature
compatibility. Explicit unused parameters of public, protected and
package-visible methods, annotated entry points and constructors remain checked
when a body exists. Compact-constructor parameters are not synthesized into
semantic declarations.

#### Rust

Closure parameters (`|a, b|`, including typed and pattern forms) are declared
parameters of the closure's own scope and are checked like function parameters,
while receiver forms (`self`, `&self`, `&mut self`, `self: Box<Self>`) are
excluded. Pattern bindings in `let`, `for`, `while`, `loop`, `if let`,
`while let`, `let`-`else` (including `captured_pattern` bindings such as
`y @ Some(x)`), `let` chains and `match` arms (including `let` guards) open
sequential scope regions visible to later guard operands, subsequent statements
and guarded branches while their own initializers, iterables and `else` branches
evaluate in the enclosing scope; shadowing a parameter before reading it still
reports `unused.parameter`. Trait implementations do not share parameter-read
evidence across `impl` blocks, matching rustc's `unused_variables` behavior.

Explicit argument reads inside macro invocation arguments, inline format
captures (`{value}`) and named format width/precision parameters
(`{value:width$}`, `{value:.decimals$}`, requiring `$` and skipping a `}` fill
character before an alignment such as `{value:}>width$}`) inside string literals
of any macro invocation count as reads of the visible value binding at the call
site. Because `{name}` still counts as a read even alongside an explicit
`name = …` argument, an unused parameter `p` in `println!("{p}", p = 7)` is not
reported (under-reporting). In standard format macros (`println!`, `print!`,
`eprintln!`, `eprint!`, `format!`, `format_args!`), the `name = …` argument
label is not counted as a read (unlike custom macros such as `take!(p = 1)`
where `p` is an ordinary read). Loop labels (`'outer: loop`) are not value
reads, and a method called only inside a macro invocation (`p.len()` in
`println!`) keeps the receiver read resolved while recording the member as
uncertain within Rust files only. For `macro_rules!` bodies, macro-name path
namespaces, raw identifiers, `#[cfg]` and changed-mode selection limits, see
[Shared Rust analysis limits](../checkers.md#shared-rust-analysis-limits).

## Configuration

**Options**: None beyond `enabled` (boolean, default `true`).

Correct:

```json
{
  "checkers": {
    "unused.parameter": {"enabled": false}
  }
}
```

Incorrect — unknown option:

```json
{
  "checkers": {
    "unused.parameter": {"ignore_prefix": "_"}
  }
}
```
