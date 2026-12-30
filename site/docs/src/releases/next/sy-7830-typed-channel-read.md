---
section: breaking
topic: Arc
---

- Outside a function, a variable with a type cannot read a channel. `x f32 := raw * 2`
  fails to compile. Before, `x` followed the channel. The editor has a quick fix that
  removes the type, such as `x := raw * 2`. When the type gives the value a different
  unit, the fix casts the value, such as `x := f32 kPa(raw * 1psi)`. The Core changes
  stored and imported Arcs in the same way.
