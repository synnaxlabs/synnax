---
section: minor
---

- The Core reads up to 64 MiB of a request that it refuses before it answers. Before, a
  client on Windows could report a lost connection instead of the Core's error when the
  request was large.
