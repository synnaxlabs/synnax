---
section: breaking
topic: Schematic symbols
---

- The schematic node config drops the equipment variants, such as `valve`,
  `solenoid_valve`, `pump`, `light`, `switch`, `custom_actuator`, and `custom_static`.
  Use `variant: "symbol"` with `spec: { type: "builtin", name: "valve" }`, or with
  `spec: { type: "custom", key }` for a custom symbol. A symbol node binds its channels
  in `states` and `commands`, not in `stateChannel` and `commandChannel`. In TypeScript,
  an equipment variant is a type error.
