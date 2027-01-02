---
section: minor
---

- An abort stage at authority 255 now moves a valve that an operator holds with absolute
  control, when the Arc and the write task of the valve run on the same Driver. On a
  virtual command channel, it always does. On a data channel, it does when the Arc
  opened before the schematic took control. Before, the Core accepted the command, but
  the Driver dropped it, so the valve did not move. If the schematic opened first, it
  still keeps a data channel. See
  [take absolute control](/reference/control/manual#take-absolute-control).
