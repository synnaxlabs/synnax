---
section: breaking
topic: Arc
---

- An integer in Arc wraps when a new unit takes it out of the range of its type, as
  integer math does. With `a i8 min := 3`, `s i8 s := a` gives -76. Before, `s` held
  180, which an `i8` cannot hold, and a large factor, such as `min` to `ns`, stopped at
  the limit of the type. Cast to a wider type, such as `s := i64 s(a)`.
- An operator on two units in Arc uses the values before they wrap for each integer of
  32 bits or less. Before, an `i32 min` compared with an `i32 ms` could give the wrong
  result.
