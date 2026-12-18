---
section: breaking
topic: C library
---

- `synnax_writer_write` and `synnax_writer_write_strings` take `group`, the position of
  a time group, in place of `index_channel`. Add each group with
  `synnax_writer_options_add_time_group` before the open. Group 0 is a valid group, so
  only NULL `timestamps` writes no time.
- `synnax_writer_options_set_arrival_timed` replaces
  `synnax_writer_options_set_auto_index`. The Core stamps each write when it arrives,
  and refuses a write that holds timestamps. With auto index, it used the timestamps
  that a write held.
