---
section: minor
---

- Keep the scale of each sensor in one place. The Library has a new **Scales** page. A
  scale turns a raw reading, such as volts, into a value in the unit you use, from two
  points, a slope and an offset, a table, or a polynomial. It also holds the serial
  number of the sensor, the date of its calibration, and the date when the next one is
  due. The page warns you when a calibration is past due, and a search finds a scale by
  its serial number. A Python or TypeScript script can make scales too, with
  `client.scales`.
