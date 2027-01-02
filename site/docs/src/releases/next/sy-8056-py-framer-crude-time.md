---
section: minor
---

- The Python client takes a time range as a `(start, end)` tuple or a mapping with
  `start` and `end` keys in `read`, `read_csv`, `read_tdms`, `open_iterator`,
  `open_async_iterator`, and `disk_usage`. The iterators take any span or timestamp form
  in `next`, `prev`, `seek_le`, and `seek_ge`, and the writers take any span form as
  `auto_index_persist_interval`.
