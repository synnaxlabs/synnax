---
section: feature
---

### Change the unit of a channel without breaking a test stand

Swap a psi sensor for one in bar, and set the channel to bar. The old samples stay in
psi, and plots show the whole history in one unit. An abort at `p > 50` still trips at
50 psi, and so do your calculations, symbols, and setpoints, until you move each one to
bar. Before you save, the Console lists the automations that need attention, and Synnax
refuses a change that would send wrong numbers to a device. See
[change the unit of a channel](/reference/channels#can-i-change-the-unit-of-a-channel).
