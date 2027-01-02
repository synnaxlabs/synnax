---
section: breaking
topic: Arc
---

- A ratio of two literals, such as `3h / 2h`, and a literal with no unit stay as they
  are when a write goes to another unit. Before, `r := 3h / 2h` and then
  `x i64 min := r` gave 60, not 1. With `limit := 2`, a flow into a variable in `min`
  and then one into a variable in `s` wrote 2 and 120, not 2 and 2. Remove any factor
  that you added to correct the value.
