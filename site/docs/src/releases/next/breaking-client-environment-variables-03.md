---
section: breaking
topic: Client environment variables
---

- Driver: set `SYNNAX_DRIVER_CA_CERT`. It ranks above the config file and the saved
  connection. `SYNNAX_CLIENT_CA_CERT` ranks below both, so a saved connection wins over
  it.
