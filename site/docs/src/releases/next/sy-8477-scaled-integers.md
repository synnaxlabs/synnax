---
section: minor
---

- A scale on a LabJack input that records to an integer channel now gives the correct
  value. Before, Synnax dropped the fraction of the reading before it applied the scale.
  A value that does not fit the channel is now the closest one that fits, and the task
  shows a warning.
