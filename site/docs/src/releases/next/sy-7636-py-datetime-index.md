---
section: breaking
topic: Python client
---

- A write of a pandas `DataFrame` with no `time` column takes its `DatetimeIndex` as the
  time of the samples, so `client.write(start, client.read(tr, channels).to_df())`
  works. In 0.62, the client ignored the index. To write samples onto stored timestamps,
  open the writer with `time_of`, and the client ignores the index.
