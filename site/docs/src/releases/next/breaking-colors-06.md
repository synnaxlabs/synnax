---
section: breaking
topic: Colors
---

- A stale schematic symbol shows a clock indicator and keeps its colors. Schematic
  symbols no longer have a staleness color, and the update removes stored staleness
  colors. In TypeScript, `stalenessColor` on a schematic symbol is a type error. Python
  schematic `*NodeConfig` types drop `staleness_color` with no error.
- A stale table cell shows the same clock in its corner and keeps its colors. The update
  removes the stored staleness colors of table cells. In TypeScript, `stalenessColor` on
  a table cell is a type error, and in Python, `ReadoutCellConfig` drops
  `staleness_color` with no error.
