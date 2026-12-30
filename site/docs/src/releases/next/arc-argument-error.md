---
section: minor
---

- An Arc function does not run in a cycle where one of its arguments has a runtime
  error, such as an integer division by zero. Before, `set_authority` and the other
  functions of the standard library ran with 0 or an empty string for that argument. A
  step of a sequence that calls such a function now waits, where it moved on before.
