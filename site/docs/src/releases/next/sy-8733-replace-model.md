---
section: feature
---

### Swap in the DAQ you have, not the one you lost

The T7 is dead and the only spare is a T4. Pick it in **Replace device**, and Synnax
checks every channel against the new hardware. The ones that fit stay where they are.
The ones that do not are listed with the reason, and you give each one a new port right
there. Names, history, plots, and schematics stay.

It works for LabJack and NI devices, and `replace` in Python and TypeScript takes the
ports too. See [Replace a device](/reference/hardware/devices#replace-a-device).
