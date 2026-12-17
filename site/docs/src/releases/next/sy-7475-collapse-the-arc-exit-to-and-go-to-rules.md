---
section: breaking
topic: Arc
---

- A flow in a stage or sequence cannot name a top-level stage or sequence, such as
  `tank_pt > 500 => abort` when `abort` is at the top level. Before, the flow stopped
  the sequence or stage that held it and started the target. Now the Arc fails to
  compile. Declare a variable in the sequence, such as `a := abort()`, and write `=> a`.
  The Core does not change stored Arcs.
