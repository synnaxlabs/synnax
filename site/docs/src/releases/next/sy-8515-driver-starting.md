---
section: minor
---

- See when a Driver is starting. After a restart, a Driver now shows "Driver is
  starting" until it takes commands. Before, it could still show "Driver is running"
  from before the restart.
- In the TypeScript client, `executeCommandSync` now throws "Driver is starting" at once
  when the Driver of the task is starting. Before, it sent a command that the Driver did
  not get, and waited for the timeout.
