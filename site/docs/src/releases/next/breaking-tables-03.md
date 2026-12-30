---
section: breaking
topic: Tables
---

- The fill of a table cell is on the cell, not in its config, so every type of cell can
  have one. The update converts stored tables and imported files. Python: pass
  `fill_color` to `Cell`, not to `TextCellConfig` or `ReadoutCellConfig`. TypeScript:
  move `fillColor` from `config` to the cell. A control cell keeps the color of its
  control in its config.
