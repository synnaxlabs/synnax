---
section: breaking
topic: Arc
---

- In 0.62, a cast from a rate to a time span kept the number of the rate, so
  `i64 ms(10hz)` was 10 ms, not the period of 100 ms. The Core rewrites each such cast
  in stored and imported Arcs and in calculated channels to a text with the same value,
  such as `i64 ms(i64(10hz))`. It adds a warning status for each one, with the Arc and
  the line. For the period of a rate, use `time.interval(10hz)`. Change Arc text that
  you keep outside Synnax.
