---
section: breaking
topic: Channels
---

- A calculated channel no longer has a time channel of its own. Its samples have the
  times of its primary input. A read of the calculated channel `temp_f` now returns only
  `temp_f`, and `frame["temp_f_time"]` stops working. Get the times with
  `frame.time("temp_f")` in Python and TypeScript. In Python, `to_df()` still indexes
  its table by time. The upgrade deletes `temp_f_time`. When something still uses it,
  the upgrade keeps it with a warning, and it gets no new samples.
