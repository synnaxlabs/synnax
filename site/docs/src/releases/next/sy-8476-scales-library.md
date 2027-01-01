---
section: minor
---

- Keep the scale of each sensor in one place, and use it in each task that reads the
  sensor. A scale turns a raw reading, such as volts, into a scaled value in the unit
  you use, from two points, a slope and an offset, a table, or a polynomial. NI,
  LabJack, EtherCAT, Modbus, OPC UA, Allen-Bradley, MQTT, Kafka, CAN, HTTP, serial, TCP,
  UDP, and WebSocket read tasks have a **Scaling** section, where you pick a scale or
  make one with no dialog. When you recalibrate a sensor, edit its scale once, and each
  task that uses it shows **Redeploy**. NI voltage and current outputs and LabJack
  analog outputs take the same scales: you send a command in psi, and the device gets
  the volts. See [scales](/reference/hardware/scales).
- The Library has a new **Scales** page. A scale also holds the serial number of the
  sensor, the date of its calibration, and the date when the next one is due. The page
  warns you when a calibration is past due, and a search finds a scale by its serial
  number. A Python or TypeScript script can make scales too, with `client.scales`.
