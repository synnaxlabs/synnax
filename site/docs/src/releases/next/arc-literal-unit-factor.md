---
section: breaking
topic: Arc
---

- Arithmetic on a literal with a unit and a number without one, such as
  `timeout i64 ms := 1s * 2`, converts the result one time. Before, `timeout` was
  2,000,000, not 2,000. This happened when the literal and the variable, return type, or
  other operand had different units. Remove any factor that you added to correct the
  value. In a sum, the number now takes the unit of the literal, so
  `timeout i64 ms := 1s + 500` is 501,000, not 1,500. Write the unit on the number, such
  as `1s + 500ms`. An integer division rounds before it converts, so `i64 ms := 1s / 2`
  is 0. Use `1000ms / 2`.
