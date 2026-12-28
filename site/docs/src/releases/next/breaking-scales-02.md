---
section: breaking
topic: Scales
---

- An upgrade disables a LabJack, EtherCAT, or NI read channel whose scale is not
  finished, such as a table with one point, because it cannot become a Library item. The
  log of the Core names the task and the channel. In 0.62, a task with such a scale did
  not start.
