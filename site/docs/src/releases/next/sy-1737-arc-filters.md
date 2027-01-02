---
section: minor
---

- Arc has first-order filters: `math.low_pass`, `math.high_pass`, and `math.band_pass`.
  For example, `tank_pt -> math.low_pass(cutoff=2hz) -> tank_pt_smooth` smooths changes
  faster than 2 Hz.
