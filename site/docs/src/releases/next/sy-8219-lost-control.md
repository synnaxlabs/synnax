---
section: minor
---

- When the Core refuses a command from a schematic, the control button now goes off at
  once, and a message gives the reason. The next command takes control again. Before,
  the button stayed on, and only the next command showed the error.
- In the TypeScript client, `writer.onEnd` calls a function when the Core or the
  connection ends the writer.
