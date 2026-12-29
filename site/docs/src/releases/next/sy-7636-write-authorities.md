---
section: minor
---

- `client.control.acquire` takes a list in `write_authorities` with one authority for
  each channel in `write`. In 0.62, such a list failed or gave the authorities to the
  wrong channels when a channel had an index channel.
