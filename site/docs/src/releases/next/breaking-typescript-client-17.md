---
section: breaking
topic: TypeScript client
---

- A field that ends in an ID is now spelled `ID`, not `Id`. The `nodeId` of an OPC UA
  channel is now `nodeID`. The client converts JSON keys the same way, so a `sensor_id`
  key in a status's details or a task's config now reads as `sensorID`. Rename these
  fields in your scripts. The Core still stores `node_id`, so stored data and Python
  scripts do not change.
