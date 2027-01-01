---
section: minor
---

- The Core now writes a cast in the Arcs, modules, and calculated channels of 0.62 where
  a product, a quotient, or a power of values with units gave a number with no unit. A
  product of volts and amps, `v * i`, becomes `f64(v * i)`. Each program keeps its
  numbers. The Core does the same when you import a file.
