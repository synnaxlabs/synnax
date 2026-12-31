---
section: minor
topic: Arc
---

- Arc now warns when a value that it knows does not fit its type in its unit, as in
  `s i8 s := 1min + 100s`, or in `s i8 s := a` after `a i8 min := 3`.
