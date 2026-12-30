---
section: minor
---

- In a stage, `valve = b_vlv_cmd` on a channel variable now takes effect in line order.
  `2 -> valve` below that line writes only to `b_vlv_cmd`, and a write above it goes to
  the channel that `valve` named before.
