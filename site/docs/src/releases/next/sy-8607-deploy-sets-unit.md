---
section: feature
---

### Set the unit once, on the sensor

Give a pressure sensor a scale from volts to psi, and its channel is in psi. When you
deploy a task, each channel takes the unit of its scale or its input, so plots,
readouts, and automations know it with nothing more to type. Swap the sensor for one in
bar, and the Console asks if new samples are in bar or if the old unit was wrong, and
lists what each answer changes. The page of the channel links to the scale that sets its
unit, so there is one place to change it. Outputs convert too: send 100 psi to a valve
controller that takes bar, and it gets 6.89. See
[units of scaled values](/reference/hardware/scales#units).
