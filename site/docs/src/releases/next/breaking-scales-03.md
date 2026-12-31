---
section: breaking
topic: Scales
---

- An NI analog or counter channel has a `scale`, the key of a
  [scale](/reference/hardware/scales) in the Library, in place of its `custom_scale`.
  Its `range` is now always in the unit of the port, such as volts, not in the unit of
  the scaled value. An upgrade turns each stored custom scale into a Library item and
  converts the range. A script that sets `custom_scale` on a channel must change: the
  Python client refuses it.
