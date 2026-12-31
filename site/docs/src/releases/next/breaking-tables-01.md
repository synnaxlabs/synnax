---
section: breaking
topic: Tables
---

- The staleness timeout of a table readout cell, which was a value cell, is a time span
  in nanoseconds, not a number of seconds. The update converts stored tables. Python:
  `ReadoutCellConfig(staleness_timeout=5)` fails, so use `5 * sy.TimeSpan.SECOND`.
  TypeScript: `stalenessTimeout: 5` fails, so use `TimeSpan.seconds(5)`.
