---
section: minor
---

- A `sy.Unreachable` that a task raises in a `multiprocessing.Pool` reaches the parent.
  Before, the parent waited forever.
