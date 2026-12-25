---
section: minor
---

- A writer in the Python or TypeScript client can write channels with different times.
  `time_groups` (`timeGroups`) names the channels that share their times, and each write
  holds the channels of one or more groups.
- `time_of` (`timeOf`) opens a writer that adds samples to the stored timestamps of
  another channel. Each write holds the time of its samples, and the Core refuses a time
  that the other channel does not store.
