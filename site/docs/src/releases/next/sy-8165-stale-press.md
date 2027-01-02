---
section: minor
---

- A command that waited more than 5 seconds for the Core, such as after a lost
  connection, is no longer sent late. The Console drops it and shows **Command not
  sent**. The off command of a momentary button has no such limit: the Console tries
  again until the Core takes it. See [manual control](/reference/control/manual).
