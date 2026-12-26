---
section: breaking
topic: Schematic symbols
---

- The schematic node config drops `value`, `string_display`, and `state_indicator`. Use
  `variant: "readout"`, which takes any channel and an optional `enumeration`. The text
  size is `level`, in place of the `size` of a state indicator, and `inlineSize` is
  optional, holds the units, and does not count the 2 px border. In TypeScript, an old
  variant is a type error. Python removes `sy.schematic.ValueNodeConfig`,
  `StringDisplayNodeConfig`, and `StateIndicatorNodeConfig`, and adds
  `ReadoutNodeConfig`.
