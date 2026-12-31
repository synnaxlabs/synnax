---
section: minor
---

- In the TypeScript client, `get`, `time`, `timeRange`, `has`, and `push` of a `Frame`
  accept a `Channel` object. A frame read by name finds a channel in a folder only when
  you retrieve it with `includePath`.
