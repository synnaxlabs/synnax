---
section: breaking
topic: TypeScript client
---

- `client.read`, `client.readLatest`, and `range.read` return `MultiSeries | Frame` for
  a value of the type `channel.Params`, which can hold one channel or a list. Before,
  the type was `Frame`, but one channel gave a `MultiSeries`. Pass a list to get a
  `Frame`.
