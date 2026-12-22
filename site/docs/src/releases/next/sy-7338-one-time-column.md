---
section: breaking
topic: Data export
---

- A CSV export has one `time` column for all its channels. Before, it had one column for
  each index channel, with the name of that channel. Change a script that reads those
  columns to read `time`. See [CSV format](/reference/ranges/export#csv-format).
- A TDMS export has one `time` group with a `time` channel and the float channels.
  Before, each index channel had a group with its name. Change a script that opens a
  group or a time channel by the name of an index channel. See
  [TDMS format](/reference/ranges/export#tdms-format).
