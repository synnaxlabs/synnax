---
section: breaking
topic: Arc
---

- An integer in Arc stops at the limit of its type when a new unit takes it out of the
  range of the type, and the automation shows a warning. With `a i8 min := 3`,
  `s i8 s := a` gives 127. Before, `s` held 180, which an `i8` cannot hold, and an `i64`
  wrapped. Cast to a wider type, such as `s := i64 s(a)`.
- An operator on two units in Arc uses the exact values for each integer of 32 bits or
  less. Before, an `i32 min` compared with an `i32 ms` could give the wrong result.
- A sum, a difference, or a product of two units in Arc that does not fit its type stops
  at the limit of the type, and the automation shows a warning. Before, it wrapped.
