---
section: breaking
topic: Tables
---

- The alignment of a table text cell is on the cell, not in its config, and a readout
  cell has one too. The update converts stored tables and imported files. Python: a
  script that passes `align="end"` to `TextCellConfig` runs, but the text stays in the
  center. Pass `align=LocationXY(x="right", y="center")` from `x.spatial` to `Cell`.
  TypeScript: move `align: "end"` out of `config`, and set
  `align: { x: "right", y: "center" }` on the cell.
