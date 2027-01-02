---
section: minor
---

- `math.derivative` in Arc gives its result a unit: a channel in psi gives psi/s, and a
  write to a channel in psi/min converts it. The derivative of a calculated channel
  converts in the same way. Before, the result had no unit.
