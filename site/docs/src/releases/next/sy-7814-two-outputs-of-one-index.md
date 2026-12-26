---
section: minor
---

- An Arc automation can send one value to several channels, such as `x -> out_a` and
  `x -> out_b`. Before, it stopped with an error when the channels shared an index
  channel.
