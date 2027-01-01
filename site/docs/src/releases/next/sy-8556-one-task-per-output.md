---
section: breaking
topic: Driver
---

- One task at a time controls an output of an NI, LabJack, or EtherCAT device, from its
  start to its stop. A second task that uses the same output now does not start, and its
  error names the task that controls the output. Before, only a shared state channel
  stopped the second task. Two tasks with no state channel, or with a state channel
  each, both started on one output. If two scripts drive one output, send the commands
  of both to the command channel of one task.
