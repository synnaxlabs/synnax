---
section: breaking
topic: Python client
---

- The Core stamps each command of a `Controller` when it arrives. In 0.62, the script
  stamped it with its own clock. `Controller.set` of an index channel raises
  `sy.ValidationError`. In 0.62, it wrote the current time in place of the value.
