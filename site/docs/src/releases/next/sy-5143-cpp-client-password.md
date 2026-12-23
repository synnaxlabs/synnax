---
section: breaking
topic: C++ client
---

- `synnax::Config` has no default password. Before, it was `seldon`. If you relied on
  that default, set `password` or `api_key`. Without either one, each call fails with a
  validation error.
