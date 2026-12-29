---
section: breaking
topic: Arc
---

- A series literal with a unit converts when a function returns it, and when `+=`, `-=`,
  or `%=` applies it to a series in another unit. Before, `return [1s]` from a function
  that returns `series i64 ms` gave `[1]`, not `[1000]`. A literal of rates converts to
  its periods, so `return [10hz]` gives `[100]`, not `[10]`. Remove any factor that you
  added to correct the value.
- A quotient of series literals in different units is now right when it is written to a
  series with no unit. Before, `ratio series i64 := [2s] / [500ms]` gave `[0]`, not
  `[4]`.
