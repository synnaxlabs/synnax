---
section: breaking
topic: Colors
---

- A stale schematic symbol shows a clock indicator and keeps its colors. Schematic
  symbols no longer have a staleness color, and the update removes stored staleness
  colors. In TypeScript, `stalenessColor` on a schematic symbol is a type error. Python
  schematic `*NodeConfig` types drop `staleness_color` with no error. Table cells keep
  their staleness color.
