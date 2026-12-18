---
section: breaking
topic: TypeScript client
---

- The client reads `SYNNAX_CLIENT_HOST`, `SYNNAX_CLIENT_PORT`, `SYNNAX_CLIENT_API_KEY`,
  and `SYNNAX_CLIENT_CA_CERT`, because the Core reads `SYNNAX_` variables as its own
  flags. `SYNNAX_HOST`, `SYNNAX_PORT`, `SYNNAX_API_KEY`, and `SYNNAX_CA_CERT` still work
  in 0.63 with a warning, and go in 0.64. The client reads an old name only when its new
  name is unset, so a shell can keep the old name for a Core.
