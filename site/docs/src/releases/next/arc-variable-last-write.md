---
section: minor
---

- An Arc variable in a sequence or stage keeps the last value that a flow writes to it.
  Before, when two flows wrote a variable in the same cycle, it changed back to the
  older value one cycle later. A `$=` variable could also change back to its initial
  value.
