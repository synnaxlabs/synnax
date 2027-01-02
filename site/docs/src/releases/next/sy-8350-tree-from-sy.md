---
section: feature
---

### Keep your test stand in Git

Three commands put the configuration of a Core in Git and bring it back.

- `sy export rig` writes one JSON file for each schematic, task, Arc automation, panel,
  and other record, in a folder for each project. The channels of a folder and their
  calculations share one file. The same records always give the same files, so a commit
  shows only what a person changed. A link that no path names, such as a panel tab with
  a record of another project, is not in the files, and the export lists each one.
- The files also hold the [retention rules](/reference/client/retention-rules). When a
  change makes the Core keep recorded data for less time, a person must pick it.
- `sy plan "rig/projects/stand 3"` shows what the files of one project change in the
  Core, and changes nothing. A record that has a new name shows as renamed, not as
  deleted and made again. When a person changed the same record in the Console since the
  last apply, the plan shows both versions.
- Each device has a file too, so the address of a PLC is in Git next to the tasks that
  read it. An apply makes the devices that you set up, such as Modbus and OPC UA
  servers, and links the tasks to them. For a device that the Driver finds, such as an
  NI module, you pick once which one the file is, and the apply moves it into the
  project. The files name the password of a device and never hold it. The plan lists
  each secret and certificate that the Core does not have.
- `sy apply "rig/projects/stand 3"` shows the same plan, asks, and writes every change
  in one transaction. A task that runs goes on with its old configuration until you
  deploy it. A task whose file you deleted stops, and the plan says so first. A channel
  with recorded data goes only when a person picks its delete by name.

An editor can check the files as you type, with the JSON Schema that `sy schema` writes.
Scripts do the same work with `client.tree` in the Python and TypeScript clients. See
[configuration in Git](/reference/client/git).
