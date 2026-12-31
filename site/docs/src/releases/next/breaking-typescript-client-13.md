---
section: breaking
topic: TypeScript client
---

- In Deno, the client needs `--allow-env=NODE_ENV`, because Immer reads `NODE_ENV` when
  it loads. Without the flag, the import throws `NotCapable`.
