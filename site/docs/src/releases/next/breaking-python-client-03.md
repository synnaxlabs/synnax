---
section: breaking
topic: Python client
---

- The client reads `SYNNAX_CLIENT_HOST`, `SYNNAX_CLIENT_PORT`, `SYNNAX_CLIENT_API_KEY`,
  and `SYNNAX_CLIENT_CA_CERT`, because the Core reads its own flags from `SYNNAX_`
  variables. `SYNNAX_HOST`, `SYNNAX_PORT`, `SYNNAX_API_KEY`, and `SYNNAX_CA_CERT` still
  work in 0.63 with a `DeprecationWarning`, and they stop working in 0.64. An old name
  applies only when its new name is unset. When the variables, a saved login, or Synnax
  Desktop turn TLS off, the client now ignores `SYNNAX_CA_CERT` with no warning. In
  0.62, it raised `ValueError` with `SYNNAX_SECURE=false`, and it turned TLS on over a
  saved login or Synnax Desktop. `SYNNAX_CLIENT_CA_CERT` keeps the 0.62 rules: it raises
  `sy.ValidationError` with `SYNNAX_CLIENT_INSECURE=true` or `SYNNAX_SECURE=false`, and
  it turns TLS on over a saved login or Synnax Desktop.
