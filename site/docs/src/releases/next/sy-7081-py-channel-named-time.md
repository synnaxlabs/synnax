---
section: breaking
topic: Python client
---

- In a write, `time` is the time of the samples, not a channel of that name. A write
  that holds only `time` fails. To write to a channel named `time`, use its key.
