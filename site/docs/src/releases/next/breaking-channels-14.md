---
section: breaking
topic: Channels
---

- A calculated channel no longer has a time channel of its own. The samples of its
  inputs set the times of its samples. A read of the calculated channel `temp_f` now
  returns only `temp_f`, and `frame["temp_f_time"]` stops working. Get the times with
  `frame.time("temp_f")` in Python and TypeScript. In Python, `to_df()` still indexes
  its table by time. The upgrade deletes `temp_f_time` when nothing uses it. Plots,
  logs, tables, and readouts of it move to the time channel of the fastest input, when
  that input has one. When an Arc automation, a calculated channel, a schematic control,
  or a task uses `temp_f_time`, the upgrade keeps it as a calculated channel with the
  expression `return time.of(temp_f)`, and a status names each use. Earlier versions
  sent these times only while something read `temp_f`. They now always come, so check
  each automation that starts on one before you upgrade. An Arc automation on a Driver
  that uses a kept channel needs a 0.63 Driver. An older Driver refuses it with the
  status "Failed to configure task". For a calculation with several inputs, the times,
  and how many there are, can differ from 0.62. A person needs access to the calculated
  channel and its inputs to read the times. A Sift stream stops sending the time
  channel, with a warning. When two calculated channels share one time channel, the
  upgrade deletes it, or keeps it with no new times when a task needs it, and a warning
  names each use.
