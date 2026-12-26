---
section: breaking
topic: Driver
---

- A Driver with no API key and no password does not start. Before, it logged in with the
  password `seldon`. If you relied on that default, run `synnax-driver login`, or set
  the password of the Core with `--password`, `SYNNAX_DRIVER_PASSWORD`, or `password` in
  the `connection` of the config file. A Driver with a saved API key and the embedded
  Driver need no change.
