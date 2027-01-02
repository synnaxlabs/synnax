---
section: breaking
topic: Schematic symbols
---

- A tank has a new scale, and a readout in place of its arrow. The update keeps a scale
  that is on, on its side, and turns an arrow into the readout: on the left or the right
  where the arrow was there, else in the center. The axis color, the text color, and the
  text size of the scale are gone. On `TankNodeConfig` in Python, with the same names in
  camel case in TypeScript:
  - `readout_visible` replaces `caret_visible`. `places` holds where the readout is, in
    place of `caret_side`.
  - `scale_side` (`left` or `right`) replaces `side`. `ticks_hidden` hides the ticks and
    the numbers of the scale.
  - `redline` and `target_channel` hold the limits and the target of the scale.
  - `axis_color`, `text_color`, and `level` are gone.
- Python: `synnax.schematic.ScaleIndicatorConfig` is removed.
  `synnax.vis.BoundedTelemConfig` holds the fields that a tank, a gauge, and a scale
  share.
