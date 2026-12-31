---
section: breaking
topic: Line plots
---

- The least tick spacing of a line plot axis is 50 pixels on X1 and 15 pixels on a
  Y-axis, so labels no longer draw in a block. The clients and the Core refuse a smaller
  `tick_spacing`. The upgrade raises each smaller value in a stored plot to the least,
  and so does an import of a file from an older version.
