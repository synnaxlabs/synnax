---
section: minor
---

- The Python client sends commands to many tasks at once, as the TypeScript client does.
  `client.tasks.execute_commands_sync` takes a list of `sy.task.NewCommand` and returns
  the final status of each task, in the order of the commands.
  `client.tasks.execute_commands` sends the commands and does not wait.
