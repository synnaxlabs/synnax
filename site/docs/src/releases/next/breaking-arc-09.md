---
section: breaking
topic: Arc
---

- An Arc import path uses handles, not names. The Core makes the handle of each Arc and
  Arc folder from its name, and the upgrade keeps every import path that works today. A
  module or a folder can now have any name, such as "Tank 1". When you rename or move a
  module or a folder, Synnax updates each import of it. When two names in one folder
  differ only in capitals, the upgrade adds a number to one of them. When a name is a
  reserved word, such as `class`, the upgrade puts `_` before it. Both update the
  imports.
