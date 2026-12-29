---
section: minor
---

- An Arc flow can carry a series from one function to the next, as in
  `tank_pt -> window() -> peak() -> tank_pt_peak`. The function on the right takes a
  series, and runs one time for each series. Before, the program compiled, and then the
  task failed to start on the Core or read wrong data on a Driver.
