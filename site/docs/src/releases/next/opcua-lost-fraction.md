---
section: minor
---

- An OPC UA read task shows a warning when an integer channel takes the values of a
  `Float` or `Double` node, since the channel drops the fraction of each value. This
  happens only when a script leaves out the `data_type` of the entry.
