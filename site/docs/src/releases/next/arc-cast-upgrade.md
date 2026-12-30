---
section: breaking
topic: Arc
---

- Two groups of casts that 0.62 compiled change in Arc. A cast from a rate to a time
  span kept the number of the rate, so `i64 ms(10hz)` was 10 ms, not the period of 100
  ms. A cast to a series, such as `series i64 ms(xs)`, no longer compiles. The Core
  rewrites them in stored and imported Arcs and in calculated channels to a text with
  the same value, such as `i64 ms(i64(10hz))` and `(xs / 1s * 1ms)`. When the cast
  dropped a unit, the Core also adds a warning status with the Arc and the line. For the
  period of a rate, use `time.interval(10hz)`. Change Arc text that you keep outside
  Synnax.
- A cast between a series of one number type and another, such as `series f64(xs)` of
  `i64` elements, did not convert the elements, so most values were wrong. The Core
  keeps the cast and adds a warning status, and the Arc does not compile until you
  remove it.
