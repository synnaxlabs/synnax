---
section: breaking
topic: Python client
---

- A client that uses TLS against a Core that does not raises `sy.NoTLS`, a subclass of
  `Unreachable`: "The Core at HOST:PORT does not use TLS. If it runs with --insecure,
  …". The rest of the message names the fix in the source that set TLS: the arguments,
  the variables, or the saved login.
