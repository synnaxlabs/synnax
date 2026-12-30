---
section: minor
---

- Start a task while its Driver is starting. The Console and the TypeScript client now
  hold the start and send it once the Driver runs. Before, the start was lost. If the
  Driver does not start within 5 seconds, the start is not sent, and an error tells you
  to start the task again. A stop, or any newer command that is sent to the task,
  cancels a start that waits. The Python client does not hold a start.
- In the TypeScript client, `executeCommandSync` keeps its wait when a Driver that still
  runs reports an error.
- When a Driver is on another minor version than the Core, a held start and
  `executeCommandSync` in the TypeScript client fail with an error that names both
  versions.
