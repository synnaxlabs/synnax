---
section: minor
---

- On Windows, `synnax update cancel` and an uninstall of the Core service wait up to 5
  seconds for the file of an update that is in use. Before, they could fail when a virus
  scanner read that file.
