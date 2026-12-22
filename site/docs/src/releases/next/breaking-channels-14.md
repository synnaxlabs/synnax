---
section: breaking
topic: Channels
---

- A calculated channel no longer has a time channel of its own. Its samples have the
  times of its primary input. A read of the calculated channel `temp_f` now returns only
  `temp_f`, and `frame["temp_f_time"]` stops working. Get the times with
  `frame.time("temp_f")` in Python and TypeScript. In Python, `to_df()` still indexes
  its table by time. The upgrade deletes `temp_f_time`. Plots and most other records
  that used it move to the time channel of the primary input. Some records keep the
  deleted channel, and a warning status lists them: a schematic control or an Arc input
  that could write to it, and each record when the primary input has no stored time
  channel. When something refuses the delete, the upgrade keeps `temp_f_time` with a
  warning that names each record that uses it, and the calculation no longer writes to
  it.
- To get the times of a calculated channel, a user needs access to the index channel of
  its primary input. Access to `temp_f_time` no longer gives them. Without that access,
  the values still arrive, a plot of the channel shows an error, and `frame.time` and
  `to_df()` raise an error that gives the key of the index channel.
