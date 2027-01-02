---
section: minor
---

- A `Frame` accepts a `Channel` object where it took a key or a name. In the Python
  client, use `frame[channel]`, `get`, `time`, and `in`. In the TypeScript client, use
  `get`, `time`, `timeRange`, `has`, and `push`. A TypeScript frame that you read by
  name finds a channel in a folder only when you retrieve it with `includePath`.
