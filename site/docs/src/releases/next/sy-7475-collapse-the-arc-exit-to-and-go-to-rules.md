---
section: breaking
topic: Arc
---

- A flow in a stage or sequence cannot name a top-level stage or sequence, such as
  `tank_pt > 500 => abort` when `abort` is at the top level. Before, the flow stopped
  the sequence or stage that held it and started the target. Now the Arc fails to
  compile. Declare a variable as the last step of the sequence, such as `a := abort()`,
  and write `=> a`. For a top-level stage, declare the variable at the top level, pass
  it to a parameter of the stage with the kind of the target (`stage` or `sequence`),
  and go to the parameter. The Core does not change stored Arcs.
- In a stage or sequence, a variable that holds a value must be above the other lines.
  The Core moves these declarations in stored and imported Arcs.
