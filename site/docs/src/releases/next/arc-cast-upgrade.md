---
section: breaking
topic: Arc
---

- Two groups of casts that 0.62 compiled no longer compile in Arc. A cast from a rate to
  a time span kept the number of the rate, so `i64 ms(10hz)` was 10 ms, not the period
  of 100 ms. The other group is a cast to a series, such as `series i64 ms(xs)`. The
  Core rewrites them in stored and imported Arcs and in calculated channels to a text
  with the same value, such as `i64 ms(i64(10hz))` and `(xs / 1s * 1ms)`. When the cast
  dropped a unit, the Core also adds a warning status with the Arc and the line. When an
  import of the Arc fails, the Core cannot tell whether `i64 ms(m.rate())` takes a rate,
  so it keeps the cast and adds a warning status. To run a flow at a rate, use
  `time.interval(10hz)`. Change Arc text that you keep outside Synnax.
- A cast from a series of one number type to another did not convert the elements: it
  read their bytes as the other type. The Core now replaces a cast between signed and
  unsigned integers of one size, such as `series u64(xs)` of `i64` elements, with a loop
  that gives the same values, or with `u64(xs[0])` where the text reads one element. It
  keeps such a cast of a full series in a module, in an Arc that imports a module, in a
  graph function with a series input, where the text has its own `len`, and in a
  statement where a loop could change the result. It also keeps a cast between other
  types, such as `series f64(xs)` of `i64` elements, where most values were wrong. For
  each cast that it keeps, the Core adds a warning status, and the Arc does not compile
  until you remove the cast.
- After `t := series u64(xs)`, a write to an element of `t` also changed `xs`. The new
  text makes a copy, so such a write changes only one of the two. The Core adds a
  warning status when an Arc has such a write.
