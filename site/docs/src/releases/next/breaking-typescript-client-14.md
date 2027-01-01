---
section: breaking
topic: TypeScript client
---

- The client no longer includes its own copy of Immer. An import map must map `immer` to
  `immer/dist/immer.production.mjs`.
