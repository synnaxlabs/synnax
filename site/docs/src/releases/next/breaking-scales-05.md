---
section: breaking
topic: Scales
---

- The nine NI force, pressure, and torque bridge channel types, such as
  `ai_force_bridge_table`, are now one type: `ai_bridge` with a
  [scale](/reference/hardware/scales). The channel reads mV/V or V/V, and its scale
  turns that into the force, pressure, or torque. An upgrade converts each stored
  channel and turns its calibration into a Library item. A script that makes one of
  these types must change.
