---
section: breaking
topic: TypeScript client
---

- `client.read`, `client.readLatest`, and `range.read` return `MultiSeries | Frame` for
  a value of the type `channel.Params`, which can hold one channel or a list. In the
  same way, `client.channels.retrieve` returns `Channel | Channel[]` for a value of the
  type `channel.PrimitiveParams`. Before, the types were `Frame` and `Channel[]`, but
  one channel gave a `MultiSeries` or a `Channel`. Pass a list to get a `Frame` or a
  list.
