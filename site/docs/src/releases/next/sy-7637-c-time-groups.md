---
section: minor
---

- A writer in the C library can write channels with different times.
  `synnax_writer_options_add_time_group` adds the channels that share their times, and
  each write names one group. `synnax_writer_options_set_time_of` opens a writer that
  adds samples to the stored timestamps of another channel.
