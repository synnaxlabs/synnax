---
section: minor
---

- A series in an Arc converts to another unit of the same dimension, as a number does.
  With `xs := [1s, 2s]`, `ys series i64 ms := xs` is `[1000, 2000]`. This works in a
  declaration, an assignment, a return, an argument, and a calculation, for every
  numeric type. Before, it failed to compile.
