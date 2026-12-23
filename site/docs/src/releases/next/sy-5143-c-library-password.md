---
section: breaking
topic: C library
---

- `synnax_client_open` has no default password. Before, it was `seldon`. If you relied
  on that default, call `synnax_options_set_password` or `synnax_options_set_api_key`.
  Without either one, the open fails with a validation error.
