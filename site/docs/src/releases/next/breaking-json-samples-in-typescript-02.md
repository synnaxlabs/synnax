---
section: breaking
topic: JSON samples in TypeScript
---

- The update does not change stored samples, so a sample that 0.62 wrote from `sensorId`
  now reads as `sensor_id`. Change code that reads `sample.sensorId` to
  `sample.sensor_id`, and `parseJSON` schemas from `sensorId` to `sensor_id`.
