---
section: feature
---

### Copy a project with its devices

An exported project now holds its devices, so a new rig can start from the setup of the
last one. `client.tree.plan_copy` lists each device in the file before anything is
written. Confirm a PLC or change its address, and pick which NI module of the new rig
each module of the old one becomes. `apply_copy` then makes the project, with its tasks
linked to those devices. The TypeScript client has `planCopy` and `applyCopy`.

No device comes along until you confirm it, and the file never holds a password. An
import in the Console still makes the project without its devices, and a status now
lists each one. See
[bring the devices of the project](/reference/visualize/share#bring-the-devices-of-the-project).
