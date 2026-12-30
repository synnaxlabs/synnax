---
section: breaking
topic: Python client
---

- `arrival_timed` replaces the writer option `auto_index`. The Core stamps each write
  when it arrives, and refuses a write that holds timestamps. With `auto_index`, it used
  the timestamps that a write held. To write data with its own timestamps, close the
  writer and open one without `arrival_timed`.
