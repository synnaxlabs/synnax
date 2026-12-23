---
section: breaking
topic: Python client
---

- `client.channels.create` and `Channel` no longer take `is_index` and `index`, and
  `client.channels.retrieve` no longer takes `is_index`. A script that passes one to
  `create` fails with a `TypeError`. Create only the data channel, and give the time of
  its samples as `time`: `writer.write({"time": now, "temperature": 20})`. The index
  channels that you have stay, and so do their samples. A channel of a range no longer
  has `is_index` and `index`.
- A writer that opens on the name `time` fails with a `ValidationError`, also when you
  have a channel with that name. Change
  `client.open_writer(start, ["time", "temperature"])` to
  `client.open_writer(start, ["temperature"])`, and keep `time` in each write. To write
  to a channel named `time`, open the writer on its key.
- A read returns only the channels that you name. Before, it added their index channels.
  Change `frame["temperature_time"]` to `frame.time("temperature")`, which replaces
  `Frame.indexes` too.
- The index of the table that `to_df()` gives always has the name `time`. Before, it had
  the name of the index channel. A read of text with a `LimitReduction` of `average` or
  `decimate` now has a table indexed by time too, unless the read names an index channel
  that you have.
