---
section: breaking
topic: LabJack
---

- A LabJack write task does not start when the port of an enabled channel is a register
  that changes the device itself, such as `POWER_LED` or `STREAM_ENABLE`. The task shows
  an error that names the register. Select an output port or disable the channel. Every
  other register still works, and so do `LUA_RUN` and `WATCHDOG_STRICT_CLEAR`.
