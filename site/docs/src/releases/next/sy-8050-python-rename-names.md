---
section: breaking
topic: Python client
---

- `client.users.rename(key, name)` replaces `client.users.change_name(key, name=name)`,
  and `update(channels)` of a `Streamer` or an `AsyncStreamer` replaces
  `update_channels(channels)`. The TypeScript client has the same names.
