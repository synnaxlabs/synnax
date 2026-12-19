---
section: breaking
topic: Arc
---

- A stage or sequence with no name needs `inline` in front of it, such as
  `start_cmd => inline stage { ... }`. Without `inline`, the Arc fails to compile. The
  Core adds `inline` to stored and imported Arcs. Add it to Arc text that you keep
  outside Synnax.
