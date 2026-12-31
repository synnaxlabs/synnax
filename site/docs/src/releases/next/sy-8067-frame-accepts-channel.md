---
section: minor
---

- In the TypeScript client, `get`, `time`, `timeRange`, `has`, and `push` of a `Frame`
  accept a `Channel` object. A frame read by name finds the channel by its path, so
  retrieve the channel with `includePath` for it, or read by key.
