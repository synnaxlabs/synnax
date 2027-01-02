---
section: breaking
topic: Arc
---

- `-x` is an error when `x` has an unsigned type, such as `u8`. Before, the result
  wrapped: `-x` was `251` for a `u8` of `5`. Write `-i16(x)` for a negative value. The
  upgrade changes `-x` to `(0 - x)` in stored Arcs and calculated channels, which gives
  the same value as before.
