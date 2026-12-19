---
section: breaking
topic: C library
---

- `synnax_client_open` logs in, so a wrong password or API key fails the open with the
  login error. Before, only the first call after it failed.
