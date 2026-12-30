---
section: minor
---

- When a stage starts, its lines take effect from top to bottom. `2 -> valve` below
  `valve = b_vlv_cmd` now writes only to `b_vlv_cmd`. Before, it wrote to the channel
  that `valve` named before that line.
