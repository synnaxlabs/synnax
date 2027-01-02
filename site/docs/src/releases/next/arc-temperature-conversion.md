---
section: minor
---

- Arc converts a reading between °C, °F, and K: a channel in °C compares with `300K`, and
  a write to a channel in °F converts it. Before, both were errors. Math does not
  convert: convert each reading first, such as `f64 K(temp) - f64 K(ambient)`.
