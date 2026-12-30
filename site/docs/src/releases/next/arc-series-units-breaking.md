---
section: breaking
topic: Arc
---

- A series literal with a unit converts when a function returns it, and when `+=`, `-=`,
  or `%=` applies it to a series in another unit. Before, `return [1s]` from a function
  that returns `series i64 ms` gave `[1]`, not `[1000]`. Remove any factor that you
  added to correct the value.
- A series of rates does not go to a series of time spans. Before, `return [10hz]` from
  a function that returns `series i64 ms` gave `[10]`, and `ys += [10hz]` added `10`.
  Both are now errors, and so is a number, such as `ys += 10hz`. Write the time spans
  instead, such as `[100ms]`.
- A quotient of series literals in different units is now right when it is written to a
  series with no unit. Before, `ratio series i64 := [2s] / [500ms]` gave `[0]`, not
  `[4]`.
