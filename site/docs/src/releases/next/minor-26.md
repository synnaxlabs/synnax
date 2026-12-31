---
section: minor
---

- The Python client edits ICDs, schematic symbols, groups, racks, tasks, and users with
  `dispatch`, as the TypeScript client does. `sy.icd`, `sy.schematic.symbol`,
  `sy.group`, `sy.rack`, `sy.task`, and `sy.user` export their actions, such as
  `sy.task.set`. `client.ni.devices` and `client.ni.chassis` have `rename`.
