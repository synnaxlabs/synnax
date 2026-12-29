---
section: breaking
topic: Schematic symbols
---

- A symbol spec drops `variant`. A symbol is no longer static or an actuator: its clicks
  set what it does. In TypeScript, `variant` on a spec is a type error, and Python drops
  it with no error. TypeScript and Python remove `schematic.symbol.Region` and
  `schematic.symbol.StateOverride`.
