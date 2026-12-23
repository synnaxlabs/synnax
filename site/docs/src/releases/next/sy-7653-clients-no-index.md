---
section: minor
---

- A data channel no longer needs an index channel. The Console creates each data channel
  with no index channel, and the channel keeps the timestamps of each write itself. In a
  script, give them as `time` in the write.
