---
section: breaking
topic: Python client
---

- `secure` and `SYNNAX_SECURE` are deprecated. They still work in 0.63 as the inverse of
  `insecure` and `SYNNAX_CLIENT_INSECURE`, and they stop working in 0.64. The client
  warns with a `DeprecationWarning` each time an argument gives `secure`, and when it
  reads `SYNNAX_SECURE` without `SYNNAX_CLIENT_INSECURE`. When `SYNNAX_CLIENT_INSECURE`
  is set, the client ignores `SYNNAX_SECURE`.
