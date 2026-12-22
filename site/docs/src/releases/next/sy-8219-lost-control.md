---
section: minor
---

- When the Core refuses a command from a schematic, the control button now goes off at
  once, and a message gives the reason. The next command takes control again. Before,
  the button stayed on, and only the next command showed the error.
- A command from a schematic now works while an automation on a computer whose clock is
  ahead commands the same channel. Before, the Core refused the command, and the button
  did nothing until you released control and took it again.
- In the TypeScript client, `writer.onEnd` calls a function when the Core or the
  connection ends the writer. The `skipsLate` option keeps a writer open when the time
  of a sample does not fit, and `writer.onLate` names each such sample that the Core did
  not store or did not stream.
