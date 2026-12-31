---
section: breaking
topic: JSON samples in TypeScript
---

- The TypeScript client keeps the keys of `json` samples when it writes and reads them,
  as the Python client does. Before, it wrote `sensorId` as `sensor_id`, and read
  `sensor_id` as `sensorId`. `parseJSON` also keeps the keys for its schema.
