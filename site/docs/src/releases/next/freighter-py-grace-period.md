---
section: minor
---

- A Python stream no longer fails with `Unreachable` on a healthy connection when the
  program stands still for more than half a second as it reads on after a long pause. In
  exchange, a writer that writes once per second finds a lost connection about 4 s later
  than before.
