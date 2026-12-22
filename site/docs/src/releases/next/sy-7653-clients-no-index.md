---
section: minor
---

- A data channel no longer needs an index channel. In the Create channel dialog, keep
  **No index**, and the channel keeps the timestamps of each write itself. In a script,
  give them as `time` in the write.
