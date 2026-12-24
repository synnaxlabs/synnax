---
section: breaking
topic: TypeScript client
---

- Range metadata is named `metadata` in every place. `Range.kv` is now `Range.metadata`,
  `client.ranges.getKV(key)` is now `client.ranges.getMetadata(key)`, the cached query
  `client.ranges.kv` is now `client.ranges.metadata`, and the `ranger.kv` namespace is
  now `ranger.metadata`. The client uses the new `/range/metadata/*` routes, so it needs
  a Core of the same release.
