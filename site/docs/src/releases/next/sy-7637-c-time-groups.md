---
section: minor
---

- A writer in the C library can write channels with different times.
  `synnax_writer_options_set_time_groups` sets the groups of channels that share their
  times, and each write names one group. `synnax_writer_options_set_time_of` names a
  channel whose stored timestamps the writer's channels take. The Core does not take
  such a writer yet, and refuses its open.
