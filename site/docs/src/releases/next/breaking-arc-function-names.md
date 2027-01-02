---
section: breaking
topic: Arc
---

- No function, sequence, stage, struct, variable, or parameter in Arc can have the name
  `select` or `len`, because it would hide the built-in function. An exported
  declaration of a module still can. The upgrade changes each stored Arc that uses one
  as a name: `len` becomes `len_1`, or the next number that is free. An import of an
  older Arc file does the same. Calculated channels do not change.
