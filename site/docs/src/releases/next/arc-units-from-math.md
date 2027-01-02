---
section: feature
---

### Units follow your math

Multiply a channel in V by one in A, and the automation knows that the result is in W.
Divide km by h and write it to a channel in m/s, and Arc converts it. You type no unit
and no factor. Before, the result had no unit, and a wrong factor gave a wrong number
with no error.

When the units do not fit, the editor shows it before you deploy: a flow in kg/s does
not go into a channel in psi. A torque and an energy do not convert either, although
both are a force times a distance. Most units that Synnax knows now work after a number,
such as `5gpm`, `2kW`, and `300lbf`, and a type takes a unit such as `f64 kg/m^3`. See
[units of a result](/reference/control/arc/reference/types#units-of-a-result).
