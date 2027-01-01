---
section: minor
---

- The TypeScript client moves records into a group with `setGroup(keys, group)`, such as
  `client.schematics.setGroup(key, group)`, on each client whose records can sit in a
  group. Pass no group to move the records out of their group. Before, a script built
  the requests with `setGroupRequest` and sent them with `client.batch.send`.
