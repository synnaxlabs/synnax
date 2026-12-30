---
section: breaking
topic: Tables
---

- A table value cell is now a readout cell, which shows a number, text, or the name of a
  state. The update converts stored tables and imported files. In scripts, `variant` is
  `"readout"`, not `"value"`. Python: `ValueCellConfig` is `ReadoutCellConfig`.
  TypeScript: `valueCellConfigZ` is `readoutCellConfigZ`.
- The settings that tables and schematics share are in one module, `vis`. Python:
  `sy.schematic.ButtonMode`, `NumericTelemConfig`, and `StalenessConfig` are
  `sy.vis.ButtonMode`, `sy.vis.NumericTelemConfig`, and `sy.vis.StalenessConfig`.
  TypeScript: the same three types and their schemas move from `schematic` to `vis`.
