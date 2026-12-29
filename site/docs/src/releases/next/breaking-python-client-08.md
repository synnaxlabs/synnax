---
section: breaking
topic: Python client
---

- `sy login` takes `--host`, `--port`, `--insecure`, and `--ca-cert`, and does not ask
  for what you give. With `--api-key-stdin`, it reads an API key from standard input and
  asks nothing, so a script can run it. See
  [Log in from a script](/reference/client/connect#log-in-from-a-script).
