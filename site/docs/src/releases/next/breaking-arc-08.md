---
section: breaking
topic: Arc
---

- Arc text cannot call `on`, `write`, `gt`, `ge`, `lt`, `le`, `eq`, or `ne`. Use the
  name of the channel or the operator, such as `tank_pt > 300 -> tank_high`. The Core
  changes stored and imported Arcs. An Arc with one of the six comparison functions
  could not start on a Driver before, and it works now. The Core turns off the automatic
  start of such an Arc on a Driver and shows a warning. Start the Arc by hand. The Core
  cannot change `on` after another node, or `write` before one. Such an Arc no longer
  compiles, and a warning names it.
