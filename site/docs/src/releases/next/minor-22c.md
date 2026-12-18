---
section: minor
---

- The TypeScript client sets the end, time range, color, and parent of a range with
  `client.ranges.setEnd`, `setTimeRange`, `setColor`, and `setParent`, as the Python
  client does. A range writes data at its start with `range.write`, and creates a nested
  range with `range.createChildRange`.
