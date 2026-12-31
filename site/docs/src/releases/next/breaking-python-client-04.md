---
section: breaking
topic: Python client
---

- A CA certificate with a choice to turn TLS off raises `sy.ValidationError` when the
  client loads its options, not `ValueError`. This applies to `ca_cert` with
  `insecure=True` or `secure=False`, and to `SYNNAX_CLIENT_CA_CERT` with
  `SYNNAX_CLIENT_INSECURE=true` or `SYNNAX_SECURE=false`.
