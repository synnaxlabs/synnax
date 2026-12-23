---
section: breaking
topic: TypeScript client
---

- The `points` limit of a feed subscription now always gives about `count` reduced
  points, with no raw samples. To draw a line plot, with raw samples at the live end or
  with `view`, `bound`, `extremesKept`, or `settling`, use the new `plot` limit.
