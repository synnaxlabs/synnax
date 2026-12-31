---
section: minor
---

- A tare now stays. When you tare a load cell, its zero stays after you stop or redeploy
  the task and after the Driver restarts, so you do not tare the stand again. The input
  shows the value that reads as zero and when you tared, with a **Clear** button. When
  you change the scale or the settings of the input, the task removes the old tare and
  warns you. CAN, UDP, TCP, serial, and WebSocket read tasks have a tare now too. In
  Python and TypeScript, read tasks have `tare` and `clear_tare` (`clearTare`). See
  [tares](/reference/hardware/scales#tare-an-input).
