---
section: breaking
topic: C++ client
---

- `channels.create` no longer takes the key of an index channel. A call that passes a
  key after the data type fails to compile. To make a channel on an index channel, set
  `index` on a `synnax::channel::Channel` and pass it to `channels.create`.
- `channels.create(name, data_type)` makes a channel that the Core stores. It made a
  virtual channel before. To make a virtual channel, pass `true` as the third argument.
