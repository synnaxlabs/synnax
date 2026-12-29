---
section: breaking
topic: Arc
---

- `struct` is now a reserved word in Arc. Change each name `struct` in your Arcs, which
  now fails with `'struct' is a reserved word and cannot be a name`. To use a channel
  with this name, write `'struct'` in single quotes. The Core does not change stored
  Arcs.
