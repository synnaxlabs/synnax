---
section: breaking
topic: Arc
---

- Integer math on series literals that overflows the element type or divides by zero is
  a compile error, as it is for numbers. Before, `s = [100] + 100` for a `series i8`
  gave -56, and `[1] / 0` stopped the function with an error each time it ran.
