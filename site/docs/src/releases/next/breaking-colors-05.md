---
section: breaking
topic: Colors
---

- A select draws only the entries of its enumeration, and so does a readout that has
  one. The Options tab no longer edits states on the node. With no enumeration, a
  readout shows the number and a select lists no options. The select and state indicator
  configs drop `options`, so set `enumeration` to the key of an enumeration instead. In
  TypeScript, `options` is a type error and `schematic.StateMapping` is removed. Python
  drops `options` with no error and removes `sy.schematic.StateMapping`.
