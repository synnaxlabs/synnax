---
section: minor
---

- A writer in the C library can write channels with different times.
  `synnax_writer_options_set_time_groups` sets the groups of channels that share their
  times, and each write names one group. `synnax_writer_options_set_time_of` names a
  channel whose stored timestamps the writer's channels take. Such a writer starts at a
  stored sample of that channel, and each write holds the time of its samples.
