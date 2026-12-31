---
section: minor
---

- The Core keeps the batches of a virtual channel apart when it sends several in one
  frame. Before, a client or a Driver could get them as one series, so an Arc on a
  Driver could miss a command that was on and off again in one frame.
