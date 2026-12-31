---
section: minor
---

- An OPC UA read task shows a warning when an integer channel takes the values of a
  `Float` or `Double` node, since the Driver drops the fraction of each value. This can
  happen when an entry has no `data_type`, or one that is not the type of its node.
