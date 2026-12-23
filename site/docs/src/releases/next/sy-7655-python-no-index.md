---
section: breaking
topic: Python client
---

- `client.channels.create` and `Channel` no longer take `is_index` and `index`, and
  `client.channels.retrieve` no longer takes `is_index`. A script that passes one to
  `create` fails with a `TypeError`. Create only the data channel, and give the time of
  its samples as `time`: `writer.write({"time": now, "temperature": 20})`. The index
  channels that you have stay, and so do their samples.
- A read returns only the channels that you name. Before, it added their index channels.
  Change `frame["temperature_time"]` to `frame.time("temperature")`, which replaces
  `Frame.indexes` too.
- The index of the table that `to_df()` gives always has the name `time`. Before, it had
  the name of the index channel.
