---
section: breaking
topic: NI
---

- The `meas_time` of an NI counter frequency or period channel is a time span in
  nanoseconds, not a number of seconds. The update converts stored tasks. In code, a
  fractional value such as `0.001` fails, but a whole number such as `2` passes and
  means 2 ns. Check every `meas_time` and `measTime` in your scripts. Python: use
  `1 * sy.TimeSpan.MILLISECOND`. TypeScript: use `TimeSpan.milliseconds(1).nanoseconds`.
