---
section: breaking
topic: Arc
---

- Arc text cannot call `on`, `write`, `gt`, `ge`, `lt`, `le`, `eq`, or `ne`. Use the
  name of the channel, or an operator such as `tank_pt > 300 -> tank_high`. An operator
  gives one value for each batch. For one value for each sample, declare a function that
  compares its input, as the Core does when it changes stored and imported Arcs. An Arc
  with one of the six comparison functions could not start on a Driver before, and it
  works now. The Core turns off the automatic start of such an Arc on a Driver and shows
  a warning. Start the Arc by hand. Two forms have no equal text, so the Core writes the
  closest form and a warning names the Arc. After `z -> on(channel=x)`, the next node
  gets only the newest value of `x`, with the time of the read, not the whole last batch
  with its times. After `x -> write(channel=y)`, the next node gets one 1 for each
  sample, not one for each batch.
