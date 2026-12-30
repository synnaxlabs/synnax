---
section: breaking
topic: Arc
---

- In a stage or a sequence, `=` cannot give a plain value variable a value that reads a
  channel. After `x := 1.0`, `x = raw * 2` fails to compile. Before, `x` followed the
  channel from that line. To write each new value, use a flow: `raw * 2 -> x`. The Core
  does not change stored Arcs with such a line.
