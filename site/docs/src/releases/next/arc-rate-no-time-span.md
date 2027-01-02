---
section: breaking
topic: Arc
---

- A rate no longer goes to a time span in Arc. A cast such as `i64 ms(10hz)` fails to
  compile, and a write such as `d i64 ms := 10hz` still does. The `period` of
  `time.interval` takes a rate, such as `time.interval(10hz)`, and now also a float
  rate, such as `time.interval(0.5hz)`. For any other time span, write the time span
  itself, such as `100ms`.
