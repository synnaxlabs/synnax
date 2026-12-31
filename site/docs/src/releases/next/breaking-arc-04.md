---
section: breaking
topic: Arc
---

- A stage, a sequence, and `next` need `=>` in front of them. A `->`, such as
  `start_cmd -> main`, fails to compile. Before, `->` acted on every value, a false
  value included. The editor has a quick fix that changes `->` to `=>`. The Core does
  not change stored Arcs. `next` now ends the stage that holds it, also in a stage that
  is not a step of a sequence.
