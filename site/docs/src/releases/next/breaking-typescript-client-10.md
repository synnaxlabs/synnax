---
section: breaking
topic: TypeScript client
---

- `caCert` now works in Deno 2.5.1 and later, for requests and streams. In Node.js and
  Bun, a client with `caCert` trusts only that CA. In Deno, it also trusts the default
  certificates of Deno.
