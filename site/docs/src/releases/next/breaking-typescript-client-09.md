---
section: breaking
topic: TypeScript client
---

- `connection.check` and `auth.createTokenlessClient` also connect with TLS by default.
  To keep cleartext, pass `insecure: true`.
