# TypeScript package layout and publishing

## Package layout

`src/index.ts` entry, tests co-located, `dist/` output (ESM `index.js`, types at
`dist/src/index.d.ts`). X, Freighter, and the Client build with
`lib({ transpiled: true })` instead: one file per source file, so `dist/` mirrors `src/`
(`dist/index.js`, `dist/index.d.ts`). Freighter and the Client set
`"sideEffects": false`. X lists the modules that still run code at load, such as
`dist/zod/parse.js`, so that a bundler keeps them. Lyra builds with
`lib({ modules: true })`, which implies `transpiled`: it has no root entry, and each
`src/<name>/index.ts` is a subpath export, such as `@synnaxlabs/lyra/button`. Standard
scripts: `build` = `vite build`, plus `check-types`, `test`, `lint`, `fix`.

## Bundling and publishing

Every dependency is either **external** (the import survives in `dist/`, and the
consumer's installer supplies the code) or **bundled** (the code is copied into
`dist/`). The choice belongs in the package's `vite.config.ts`
`rolldownOptions.external` array. A transpiled package bundles nothing: every runtime
import stays in `dist/`, so each one is a `dependencies` or `peerDependencies` entry.
The Client is the one exception. Its `vendor-immer` step copies Immer's production build
to `dist/immer.js` and points the `from "immer"` imports at that copy, because Immer's
other builds read `process.env.NODE_ENV` at load, which Deno refuses without
`--allow-env` and a page with no bundler does not have. Immer stays in `dependencies`
only for the `import type { Draft }` lines in the emitted `.d.ts` files.

> **Externalize what appears in your public API surface, or what must exist exactly
> once. Bundle everything else.**

A bundled package is duplicated per consumer and frozen at build time. The decisive cost
is identity: two copies of a class are two different classes, so `instanceof` returns
false across them. `Series`, `TimeStamp`, and the React element type all depend on
identity.

### The four tiers

| Tier                 | Packages                                                   | Decision        |
| -------------------- | ---------------------------------------------------------- | --------------- |
| 1. Our own stack     | `@synnaxlabs/{x,freighter,alamos,client,drift,lyra,pluto}` | Always external |
| 2. Framework         | `react`, `react-dom`, `react-redux`, `@reduxjs/toolkit`    | External, peer  |
| 3. Shared vocabulary | `zod`                                                      | External        |
| 4. Private machinery | monaco, mathjs, d3-scale, `@synnaxlabs/arc`                | Bundle          |

Tiers 1 to 3 cross a package boundary: a `Series` from the Client must satisfy
`instanceof Series` in Pluto, and a Zod schema from the Client must compose with a
consumer's schemas. Tier 4 never leaves the package that bundles it. `@synnaxlabs/arc`
is tier 4 because Pluto uses only its grammar constants, never its types.

Tier 2 holds anything that keeps hidden module state the app and the library must share.
React owns the hook dispatcher; `react-redux` owns the store context that Drift's
`Provider` writes and its `useSelector` reads. A second copy gives the library its own
empty context, so a peer range that fails loudly at install beats a duplicate that fails
at runtime.

### Declaring the result

| Situation                                                 | Field              |
| --------------------------------------------------------- | ------------------ |
| External, and the app owns the version and needs one copy | `peerDependencies` |
| External, and we own the version                          | `dependencies`     |
| Bundled                                                   | `devDependencies`  |

A `.d.ts` reference counts as public surface. When `dist/**/*.d.ts` names a package, a
consumer's typecheck resolves it, so it must be external and declared, even when nothing
imports it at runtime.

Verify against the built output, not the source: read the bare imports in `dist/**/*.js`
and the `from "..."` references in `dist/**/*.d.ts`, then compare with the manifest.
Anything imported but not declared breaks the consumer's install. Anything declared but
never imported is bundled machinery in the wrong field.

### Source maps

`configs/vite`'s `lib` plugin emits maps from every package. Production builds use
`sourcemap: "hidden"` when the package sets `publishSourcemaps: false`, so the map lands
on disk for the Console build to chain but no `sourceMappingURL` points a consumer at a
file the tarball omits. Pluto is the only opt-out; its maps are 17MB gzipped.
