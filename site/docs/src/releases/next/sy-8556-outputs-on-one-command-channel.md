---
section: breaking
topic: Driver
---

- A write task of an NI, LabJack, or OPC UA device with two outputs on one command
  channel still starts after the update. Its last output on that channel follows the
  commands, as before. The task never drove the earlier outputs, so they now show as
  switched off. To use them, give each its own command channel, then switch them on.
