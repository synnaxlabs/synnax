---
section: breaking
topic: Tables
---

- The alignment of a table text cell is on the cell, not in its config, and a readout
  cell has one too. The update converts stored tables and imported files. Python:
  `TextCellConfig(align="end")` fails, so pass `align=LocationXY(x="right", y="center")`
  from `x.spatial` to `Cell`. TypeScript: remove `align: "end"` from `config`, and set
  `align: { x: "right", y: "center" }` on the cell.
