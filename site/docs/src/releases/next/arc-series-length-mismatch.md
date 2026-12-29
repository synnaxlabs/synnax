---
section: breaking
topic: Arc
---

- An operation on two series whose literals give them different lengths, such as
  `[1, 2] + [1]`, is a compile error (`E2012`). Before, it compiled and stopped the
  function with an error each time it ran.
