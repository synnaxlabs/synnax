---
section: breaking
topic: Text styles
---

- A text style reference replaces the text level of a line plot and a schematic. It is a
  style of the Library, `{ type: "named", key }`, or a fixed size and weight,
  `{ type: "fixed", size, weight }`. The update keeps the size and weight of each stored
  title, label, and readout.
  - Python: `sy.lineplot.Title.text_style` replaces `level`, and `label_style` replaces
    `label_level` on an axis. Each takes a `sy.text.NamedRef` or a `sy.text.FixedRef`.
  - TypeScript: `title.textStyle` replaces `title.level`, and `labelStyle` replaces
    `labelLevel` on an axis.
  - In a schematic, `text_style` (`textStyle` in TypeScript) replaces `level` on a
    readout, a text box, a scale, a tank, and the label of a symbol or a line. A
    setpoint and a gauge keep `level`.
