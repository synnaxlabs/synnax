---
section: breaking
topic: Python client
---

- `sy login` asks "Connect without TLS?" in place of "Secure connection?", and its
  default is TLS. When it cannot reach the Core, it prints the cause, such as a Core
  that does not use TLS.
