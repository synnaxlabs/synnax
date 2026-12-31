---
section: breaking
topic: Arc
---

- Two groups of casts that 0.62 compiled change in Arc. A cast from a rate to a time
  span kept the number of the rate, so `i64 ms(10hz)` was 10 ms, not the period of 100
  ms. A cast to a series, such as `series i64 ms(xs)`, no longer compiles. The Core
  rewrites them in stored and imported Arcs and in calculated channels to a text with
  the same value, such as `i64 ms(i64(10hz))` and `(xs / 1s * 1ms)`. When the cast
  dropped a unit, the Core also adds a warning status with the Arc and the line. To run
  a flow at a rate, use `time.interval(10hz)`. Change Arc text that you keep outside
  Synnax.
- A cast from a series of one number type to another did not convert the elements: it
  read their bytes as the other type. From signed to unsigned integers of one size, and
  back, the values were right for the numbers that both types hold, and the Core writes
  a loop with the same values. For other types, such as `series f64(xs)` of `i64`
  elements, most values were wrong. The Core keeps such a cast and adds a warning
  status, and the Arc does not compile until you remove it.
