---
section: breaking
topic: Core
---

- On Windows and macOS, a Core with the address `localhost` no longer starts while
  another program uses its port on the same computer. Before, the Core started, but
  `localhost` opened the other program. The error names that program: stop it, or give
  the Core another port in `--listen`.
