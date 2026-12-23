---
section: breaking
topic: TypeScript client
---

- When TLS is off, the TypeScript client ignores the old `SYNNAX_CA_CERT` with no
  warning, because a shell can hold it for the Core. In 0.62, `SYNNAX_CA_CERT` with
  `SYNNAX_SECURE=false` was an error, and with an insecure Synnax Desktop it turned TLS
  on. To use a CA with an insecure Synnax Desktop, set `SYNNAX_CLIENT_CA_CERT`.
  `SYNNAX_CLIENT_CA_CERT` with `SYNNAX_CLIENT_INSECURE=true` or `SYNNAX_SECURE=false` is
  still an error.
