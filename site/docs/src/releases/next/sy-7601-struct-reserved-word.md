---
section: breaking
topic: Arc
---

- `struct` is now a reserved word in Arc. The upgrade changes each stored Arc and
  calculated channel that uses it as a name. A name of your own becomes `struct_1`, or
  the next number that is free, and so does an Arc module or a folder of modules named
  `struct`. A channel keeps its name, and the text gets quotes around it: `'struct'`. An
  import of an older Arc file does the same. Change the name in the Arc code that you
  keep outside Synnax, which now fails with
  `'struct' is a reserved word and cannot be a name`.
