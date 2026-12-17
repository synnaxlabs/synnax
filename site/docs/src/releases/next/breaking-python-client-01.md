---
section: breaking
topic: Python client
---

- `sy.Synnax(...)` connects with TLS by default. To connect to a Core that runs with
  `--insecure`, such as the service of the Windows installer, pass `insecure=True`, or
  set `SYNNAX_CLIENT_INSECURE=true`. A `ca_cert` with `insecure=True` is an error. A
  Core that `sy login` or Synnax Desktop saved keeps its saved TLS setting.
