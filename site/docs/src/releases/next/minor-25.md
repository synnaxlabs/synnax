---
section: minor
---

- The Python client moves any record that can sit in a group with
  `set_group(keys, group)`, such as `client.schematics.set_group(key, group)`. Before,
  only channels and racks had it. Pass no group to move the records out of their group.
