---
section: minor
---

- An Arc can give a series expression of only literals to a typed series, such as
  `s series i64 := [1] + 1` or `return [1] + 1` from a function that returns
  `series i64`. Before, it failed to compile with a type mismatch.
