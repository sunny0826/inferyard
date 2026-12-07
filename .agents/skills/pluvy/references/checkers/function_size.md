# `function_size`

[Back to the checker index](../checkers.md)

Reports function metric violations. One checker owns all five function
diagnostics, `size.lines`, `size.statements`, `size.complexity`, `size.nesting`
and `size.parameters`, and its single `enabled` switch controls all of them.

**Severity**: error for every one of the five diagnostics.

**Languages**: every analyzer.

Metrics are syntax metrics, not compiler control flow graphs, so case and
exception semantics differ between languages. Complexity starts at one and
increments for recognized branches, loops, catches, non-default cases,
conditional expressions, comprehension decisions and short circuit operators.
Nesting counts nested recognized control constructs; Python `elif` alternatives
share their parent's depth. Blank lines, comments and Python docstrings are
excluded from the line span, while signatures and nested bodies are counted.
Nested functions receive independent control-flow checks and do not inflate the
enclosing function's complexity. Formatting and line length stay language-tool
checks.

| Language | Language-specific metric rules |
| --- | --- |
| Go and Python | Go grouped parameter names count separately, and Go receivers plus Python `self`/`cls` do not consume the argument budget. |

#### Java

Java measures methods, constructors, compact record constructors and lambdas; its
receivers do not consume the argument budget and varargs count once. Its control
metrics count branches, loops including enhanced `for`, catches, non-default
switch labels, ternaries and short-circuit operators, with nested lambdas
measured independently.

#### Rust

Rust measures functions and closures; `self` receivers (`self`, `&self`,
`&mut self`, `self: Box<Self>`) do not consume the argument budget, comments
inside parameter lists are ignored, and each top-level parameter pattern counts
once (including wildcard `_` closure parameters such as `|_, _| 0`). Complexity
counts `if`/`else if`, `if let`, `for`, `while`, `loop`, each `match` arm, `?`
and short-circuit operators; `else if` chains nest one level deeper, as in Java.
Nested closures and nested items are measured independently.

Statements include `let`/`const`/`static` declarations, expression statements
(including semicolon-free control expressions in statement position), loop body
statements, branch tails of non-value `if`/`match` expressions, and tail
expressions of blocks in statement position. A function body is a value position
only when it declares a non-unit return type (`-> T` where `T` is not `()`):
its tail expression does not count as a statement, whereas a unit-returning
function's tail expression counts as a statement. Closure bodies treat ordinary
tail expressions as value positions while semicolon-free control expressions at
the tail of a closure block still count as statements. Semicolon-free
expressions inherit value position in `let`/`const`/`static` initializers, call
arguments, `return`, non-unit function tails, value-positioned closure
expression bodies and `match` arms, and branch tails of value-positioned
`if`/`else if`/`match` expressions; non-tail or semicolon-terminated
`if`/`match` statements and inner statements of multi-statement value blocks
(excluding only the tail value) still count. For changed-mode item/block
selection limits, see
[Shared Rust analysis limits](../checkers.md#shared-rust-analysis-limits).

## Configuration

**Options**: `enabled` (boolean, default `true`); `lines` (integer, at least 1,
default 50); `statements` (integer, at least 1, default 50); `complexity`
(integer, at least 1, default 10); `nesting` (integer, at least 1, default 3);
`parameters` (integer, at least 1, default 5). Maxima are inclusive; strings,
booleans and fractions are rejected.

Correct — per-metric thresholds are checker options and may be set one by one:

```json
{
  "checkers": {
    "function_size": {"lines": 40, "complexity": 8}
  }
}
```

Incorrect — the five thresholds are named `lines`, `statements`, `complexity`,
`nesting` and `parameters`; `max_lines` is not one of them, and a separate
`size.lines` checker entry is rejected because the five `size.*` diagnostics are
not independently configurable:

```json
{
  "checkers": {
    "function_size": {"max_lines": 40},
    "size.lines": {"maximum": 40}
  }
}
```

An approved next-line exception for one metric names that diagnostic ID, for
example `size.lines`, never the `function_size` checker key.
