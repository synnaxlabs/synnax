---
section: breaking
topic: C++ client
---

- `channels.create` no longer takes the key of an index channel. A call that passes a
  key after the data type fails to compile. Make the channel with a name and a data
  type. To write to it, put its key in `time_groups` of the `WriterConfig`, and give
  each frame the time of the group with `emplace_time`.
- `channels.create(name, data_type)` makes a channel that the Core stores. It made a
  virtual channel before. To make a virtual channel, pass `true` as the third argument.
