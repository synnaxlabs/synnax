---
section: breaking
topic: Arc
---

- A top-level stage or sequence with a name needs `()` after the name, in its
  declaration and in each flow that starts it, such as `sequence main() { ... }` and
  `start_cmd => main()`. Without `()`, the Arc fails to compile. Each flow starts its
  own `main`, and the two can run at the same time. To keep one `main` for all the flows
  that name it, as before, declare it with a variable, such as
  `main := sequence { ... }`, and start it with `start_cmd => main`. The Core changes
  stored and imported Arcs to the variable form. Change Arc text that you keep outside
  Synnax.
