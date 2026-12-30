---
section: breaking
topic: Colors
---

- Python: these fields hold a `NamedRef` or a `FixedRef`:
  - `Label.color` and `Range.color`
  - `sy.log.ChannelEntry.color` and `sy.Panel.color`
  - the colors of `sy.table.TextCellConfig` and `sy.table.ReadoutCellConfig`
  - every stroke, fill, text, level, and axis color of the schematic `*NodeConfig` and
    `*EdgeConfig` types, such as `TankNodeConfig.fill_color`

  `labels.create(name=..., color=...)`, `ranges.create(...)`, `sy.Range(...)`, and
  `set_color` still take a color, such as `"#FF0000"`, and keep it as a fixed color. A
  model that you build, such as a `sy.Label`, takes a reference: use
  `sy.color.to_ref("#FF0000")`.
