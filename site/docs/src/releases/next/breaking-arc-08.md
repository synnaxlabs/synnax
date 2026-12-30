---
section: breaking
topic: Arc
---

- An Arc import path uses handles, not names. The Core makes the handle of each Arc and
  Arc directory from its name, and the upgrade keeps every import path that works today.
  A module or a directory can now have any name, such as "Tank 1". A new name no longer
  changes the import path, so a renamed module does not break the Arcs that import it.
