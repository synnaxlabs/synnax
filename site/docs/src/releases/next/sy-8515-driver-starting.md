---
section: minor
---

- See when a Driver is starting. After a restart, a Driver now shows "Driver is
  starting" until it takes commands. Before, it could still show "Driver is running"
  from before the restart. The dialogs that connect a device show it too.
- In the TypeScript and Python clients, a command that waits for its reply now fails at
  once with "Driver is starting" when the Driver of the task is starting. Before,
  `executeCommandSync` and `execute_command_sync` sent a command that the Driver did not
  get, and waited for the timeout. In Python, this includes the `start` and `stop` of a
  task. In TypeScript, a start waits for the Driver instead.
- In the Python client, `execute_command` and `execute_commands` now also fail with
  "Driver is starting" and send nothing. Before, the command was lost with no error.
