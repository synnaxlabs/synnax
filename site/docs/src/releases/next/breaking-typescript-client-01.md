---
section: breaking
topic: TypeScript client
---

- `new Synnax(...)` connects with TLS by default. To connect to a Core that runs with
  `--insecure`, such as the service of the Windows installer, set `insecure: true`, or
  set `SYNNAX_CLIENT_INSECURE=true`.
