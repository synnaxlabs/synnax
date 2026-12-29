---
section: breaking
topic: Schematic symbols
---

- Python: `sy.schematic` no longer exports the `*NodeConfig` class of each built-in
  symbol, such as `ValveNodeConfig` and `LightNodeConfig`. A schematic stores each of
  these symbols as a `SymbolNodeConfig`. Use it with a `symbol.BuiltinRef` or a
  `symbol.CustomRef`.
