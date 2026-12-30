Status text: @../docs/agents/status.md

# Arc

DSL for hardware control sequences: reactive event-driven stages, channel-based
communication, stateful variables. Compiles to WebAssembly; runtimes provide host
functions. Language spec: `arc/docs/spec.md`.

## Layout (multi-language)

- `arc/go` — parser → analyzer → compiler pipeline, LSP, formatter, STL, Go runtime.
  Entry: `arc.CompileText`/`arc.CompileGraph` against a caller-built root scope
  (`symbol.NewRoot`).
- `arc/cpp` — embedded runtime (WASM execution, scheduler, state) used by the Driver's
  Arc task (`driver/arc/`).
- `arc/ts` — `@synnaxlabs/arc`: grammar/syntax utilities for editors.

## Language gotchas

- Logical operators (`and`/`or`/`not`) take `bool` or `series bool` only. With a series
  operand, `and` and `or` do not short-circuit. `^` is exponentiation; there are no
  bitwise operators.
- Stage flows run concurrently each cycle; no same-tick read-after-write, except that
  `=` on a channel alias applies before the other items of the stage; first truthy `=>`
  transition in line order wins; stage entry ignores pre-activation channel writes.
  Details + test patterns: `docs/agents/integration-test.md`.
