---
section: feature
---

### Keep your test stand in Git

Three commands put the configuration of a Core in Git and bring it back.

- `sy export rig` writes one JSON file for each schematic, task, Arc automation, panel,
  and other record, in a folder for each project. The same records always give the same
  files, so a commit shows only what a person changed.
- `sy plan "rig/projects/stand 3"` shows what the files of one project change in the
  Core, and changes nothing. A record that has a new name shows as renamed, not as
  deleted and made again. When a person changed the same record in the Console since the
  last apply, the plan shows both versions.
- `sy apply "rig/projects/stand 3"` shows the same plan, asks, and writes every change
  in one transaction. A task that runs goes on with its old configuration until you
  deploy it. A task whose file you deleted stops, and the plan says so first.

Scripts do the same with `client.tree` in the Python and TypeScript clients. The files
do not hold channels, devices, or secret values yet.
