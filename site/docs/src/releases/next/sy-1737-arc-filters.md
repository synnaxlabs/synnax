---
section: minor
---

- Arc has filters: `math.low_pass`, `math.high_pass`, and `math.band_pass`. For example,
  `tank_pt -> math.low_pass(cutoff=2hz) -> tank_pt_smooth` smooths changes faster than 2
  Hz. Set `order` from 2 to 8 for a Butterworth filter, which cuts more sharply.
