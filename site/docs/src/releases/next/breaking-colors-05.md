---
section: breaking
topic: Colors
---

- A select or state indicator draws only the entries of its enumeration, and the Options
  tab no longer edits states on the node. A node with no enumeration draws no states: a
  state indicator shows "Unknown", and a select lists no options. The select and state
  indicator configs drop `options`, so set `enumeration` to the key of an enumeration
  instead. In TypeScript, `options` is a type error and `schematic.StateMapping` is
  removed. Python drops `options` with no error and removes `sy.schematic.StateMapping`.
