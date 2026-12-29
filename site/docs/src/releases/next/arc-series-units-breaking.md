---
section: breaking
topic: Arc
---

- A series literal with a unit converts when a function returns it, and when `+=`, `-=`,
  or `%=` applies it to a series in another unit. Before, `return [1s]` from a function
  that returns `series i64 ms` gave `[1]`, not `[1000]`. Remove any factor that you
  added to correct the value.
