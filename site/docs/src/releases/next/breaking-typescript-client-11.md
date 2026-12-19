---
section: breaking
topic: TypeScript client
---

- In Deno, the client now reads the file at `SYNNAX_CLIENT_CA_CERT`, so Deno needs
  `--allow-read` for it. Without the flag, the client throws a `ValidationError` that
  names the flag. In 0.62, `SYNNAX_CA_CERT` only turned on TLS in Deno.
