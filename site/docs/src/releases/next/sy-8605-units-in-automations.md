---
section: feature
---

### Automations check the units of your channels

Write `ox_tank_pressure > 50psi` for a tank that reports bar, and the automation
compares with 3.447 bar. Compare a pressure with a temperature, and the editor shows the
error before you deploy. A write converts too: `p_psi -> p_bar` writes bar.

Your running automations keep their meaning. One from before its channel had a unit
reads the same numbers as before. When a sample arrives in a unit that does not convert,
such as °C from a sensor on the wrong port, the automation skips it and tells you, so a
wrong number never opens a valve. See
[units of channels](/reference/control/arc/reference/types#units-of-channels).
