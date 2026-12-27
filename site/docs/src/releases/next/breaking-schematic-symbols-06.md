---
section: breaking
topic: Schematic symbols
---

- The `control` of a schematic node config holds only `hidden`. It drops `authority`,
  `chipHidden`, and `indicatorHidden` (`chip_hidden` and `indicator_hidden` in Python).
  In TypeScript, a dropped field is a type error, and Python drops it with no error. The
  update keeps the control icon hidden on each symbol that hid both parts.
