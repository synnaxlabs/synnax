---
section: minor
---

- `%` and `%=` in Arc work on `f32` and `f64` values, such as `5.5 % 2.0`. Before, the
  code passed the checks in the editor, and then the Arc failed to compile.
