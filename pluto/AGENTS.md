TypeScript development rules for this package: @../docs/agents/toolchains/typescript.md

CSS rules: @../docs/agents/toolchains/css.md

UI and UX rules: @../docs/agents/ux/principles.md

Status text: @../docs/agents/status.md

## Namespace casing encodes thread safety

- **lowercase** namespaces (`aether`, `flux`, `lineplot` from `@/lineplot/aether`) are
  safe on the Aether worker thread: no React, no DOM.
- **PascalCase** namespaces (`Button`, `LinePlot`, `Status`) are main-thread only: they
  use React and/or the DOM. Never import them from worker code.

A feature often ships both: `LinePlot` (React components) and `lineplot` (its Aether
worker counterpart). Aether names worker functions like hooks, so the React Compiler and
its lint rules skip every lowercase namespace (`configs/eslint/compiler.ts`). Follow the
casing when adding a module: a hook in a lowercase namespace is never compiled or
linted, and a hook-named worker function in a PascalCase one crashes the worker.

## Live-Core tests

Query/flux specs (e.g. `channel/queries.spec.ts`, `rack/queries.spec.ts`,
`synnax/aether/provider.spec.ts`) connect to a real Core. See "Live-Core tests" in
`docs/agents/testing.md`.
