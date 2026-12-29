---
section: breaking
topic: TypeScript client
---

- While the client knows that the TLS connection to the Core fails, the
  `DisconnectedError` of each request now has the TLS error, such as
  `UntrustedCertificate`, as its `cause`.
