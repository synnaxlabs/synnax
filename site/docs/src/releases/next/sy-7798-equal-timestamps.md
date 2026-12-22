---
section: breaking
topic: Channels
---

- A write to an index channel fails when a timestamp is the same as the one before it,
  with "must be after" in the error. In 0.62, only an earlier timestamp failed. Samples
  that already share a timestamp stay as they are. An Arc automation that gets the same
  time twice stores the second sample 1 ns after the first.
