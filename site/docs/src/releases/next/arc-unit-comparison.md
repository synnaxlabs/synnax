---
section: breaking
topic: Arc
---

- A comparison of two units in Arc uses the values before they wrap, for a series and
  for a 64-bit integer. With `i8` elements, `[3min] > [100s]` gives `[true]`. Before, it
  gave `[false]`, because 180 s does not fit an `i8`. A quotient or a remainder of two
  series in two units, such as `[3min] / [2s]`, now gives the same result as for two
  numbers.
