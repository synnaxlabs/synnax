---
section: breaking
topic: Schematic symbols
---

- The `label` and `control` of a schematic node config drop `orientation`. Set the side
  of each in `places.items` of the config, such as
  `places: { items: [{ item: "label", side: "left" }] }`. A side is relative to the
  symbol before it flips and turns. In TypeScript, `orientation` on a label is a type
  error, and Python drops it with no error. The update moves stored schematics and
  imports.
