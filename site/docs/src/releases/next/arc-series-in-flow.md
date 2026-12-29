---
section: minor
topic: Arc
---

- An Arc flow can carry a series from one function to the next, as in
  `tank_pt -> window() -> peak() -> tank_pt_peak`. The next function takes a series, and
  runs one time for each series. Before, the program compiled, and then the task failed
  to start on the Core. On a Driver, the next function read wrong data or stopped with
  an error.
