---
section: breaking
topic: Schematic symbols
---

- A gauge and a scale store the same fields for the value, the color, and the limits.
  The update keeps the color, the range, the thickness of the bar, and the place of each
  one on your schematics. A gauge takes the preset size closest to the size it had, so
  its width can change by up to 20 px. Python names, with the same names in camel case
  in TypeScript:
  - On both, `bar_color` is the color of the bar, a named color or a fixed color. It
    replaces `stroke_color` on a gauge and `level_color` on a scale. A color with no
    alpha hides the bar, in place of `level_hidden`.
  - On a gauge, `size` replaces `level`, and `shape` sets how much of a circle the ring
    covers: `two_thirds` (the default), `three_quarters`, or `half`.
  - On a scale, `length` and `bar_width` replace `dimensions`, `readout_hidden` replaces
    `caret_hidden`, and `size` replaces `level`. `side`, `caret_side`, `axis_color`, and
    `text_color` are gone: the numbers are right of a standing bar and under a lying
    one.
