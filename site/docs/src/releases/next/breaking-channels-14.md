---
section: breaking
topic: Channels
---

- A calculated channel no longer has a time channel of its own. With one input, its
  samples have the times of that input. With several, they have
  [times of their own](/reference/channels/calculated#output-times). A read of the
  calculated channel `temp_f` now returns only `temp_f`, and `frame["temp_f_time"]`
  stops working. Get the times with `frame.time("temp_f")` in Python and TypeScript. In
  Python, `to_df()` still indexes its table by time. The upgrade deletes `temp_f_time`
  when nothing uses it. Plots, logs, tables, and readouts of it then show the times of
  the fastest stored input, or a deleted channel when no input is stored. When an Arc
  automation, a calculated channel, a schematic control, or a task uses `temp_f_time`,
  the upgrade keeps it as a calculated channel with the expression
  `return time.of(temp_f)`, and a status names each use. Earlier versions sent these
  times only while something read `temp_f`. They now always come, so check each
  automation that starts on one before you upgrade. For a calculation with several
  inputs, the times, and how many there are, can differ from 0.62. When two slow inputs
  send at almost the same moment, the live value can use the old sample of one input
  until the other arrives. If they send several samples at once, only the last result
  may show live. The last value and the stored history are right. An automation that
  reads such a calculation can act on the mixed value for a moment. This can happen when
  both inputs send less than about 1.3 samples a second, and their samples have equal
  times but arrive apart, arrive in blocks, or arrive against the order of their times.
  It does not happen when each sample arrives in the order of its time. A person needs
  access to `temp_f`, its inputs, and the kept `temp_f_time` to read `temp_f_time`. A
  Sift stream stops sending the time channel, with a warning. When two calculated
  channels share one time channel, the upgrade deletes it, or keeps it with no new times
  when a task needs it. A warning names each use of it.
- A user who can read a calculated channel can read its times. Access to `temp_f_time`
  no longer gives them.
- The same is true for a channel that you write: access to its data channel gives its
  times, and access to its time channel alone gives nothing. The upgrade takes the time
  channel out of each access policy and never adds the data channel. If a policy names
  only the time channel, add `retrieve` on the data channel to it.
