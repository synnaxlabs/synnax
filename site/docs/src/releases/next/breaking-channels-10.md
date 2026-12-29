---
section: breaking
topic: Channels
---

- A channel no longer holds a calculation. `sy.Channel` and the TypeScript
  `channel.Channel` no longer have `expression` or `operations`, and `sy.Channel` no
  longer has `status`. Create a calculated channel with `calculations.create`, and read
  its expression from the calculation. Python: `sy.channel.Operation` is removed, so use
  the `sy.calculation` operations, and `channels.retrieve` no longer takes
  `include_status`.
