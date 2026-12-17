---
section: minor
---

- Python has `CrudeTimeRange`: a `TimeRange`, a `(start, end)` tuple, or a mapping with
  `start` and `end` keys. `TimeRange(...)`, `TimeRange.clamp`, `contains`,
  `overlaps_with`, and the `time_range` of a `Series` take each form.
