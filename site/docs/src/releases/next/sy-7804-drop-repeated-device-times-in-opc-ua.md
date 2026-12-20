---
section: breaking
topic: Driver
---

- An OPC UA read task that takes its timestamps from the server drops a sample whose
  timestamp is not after the last one in the index channel. After 5 seconds with no new
  timestamp, the task shows the warning "Index timestamps not increasing". Before, the
  task stored a repeated timestamp, and it stopped on an earlier one. See
  [Use server timestamps](/reference/hardware/opc-ua/read-task#use-server-timestamps).
