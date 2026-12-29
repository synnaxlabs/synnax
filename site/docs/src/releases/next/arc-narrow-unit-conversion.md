---
section: breaking
topic: Arc
---

- An 8-bit or 16-bit integer in Arc wraps when a new unit takes it out of the range of
  its type, as integer math does. With `a i8 min := 3`, `s i8 s := a` gives -76. Before,
  `s` held 180, which an `i8` cannot hold. An operator on two units, such as `a > s`,
  and a factor above the `i32` range, such as `min` to `ns`, do not change. Cast to a
  wider type, such as `s := i64 s(a)`.
