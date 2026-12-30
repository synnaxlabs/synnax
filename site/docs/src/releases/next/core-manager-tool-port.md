---
section: breaking
topic: Core
---

- On Windows and macOS, a Core with the address `localhost`, `0.0.0.0`, or `::` no
  longer starts while another program uses its port, such as an editor or SSH that
  forwards the same port. Before, the Core started and other computers could often reach
  it, but some connections on this computer opened the other program. On every system, a
  listener with `loopback: true` now also refuses a port that another program holds on
  `::1`. The error names that program: stop it, or give the Core another port.
