---
section: breaking
topic: Core
---

- On Windows and macOS, a Core with the address `localhost` no longer starts while
  another program uses its port, such as an editor or SSH that forwards the same port.
  Before, the Core started and other computers could often reach it, but some
  connections on this computer opened the other program. The error names that program:
  stop it, or give the Core another port in `--listen`.
