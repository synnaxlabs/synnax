---
section: breaking
topic: Core settings
---

- The Core does not start when a config file or a `SYNNAX_*` environment variable gives
  a setting a value of the wrong type, and the error names the setting. Before, it used
  zero, `false`, or no text with no message, so `disk-reserve: plenty` turned the
  reserve off. Examples are `30d` for a number, `yes`, `no`, `on`, or `off` for a
  switch, and a list for a text. Write `true` or `false` for a switch.
- In a `listen` list, `advertise`, `loopback`, and `plain-loopback` follow the same
  rule. They also take `true` in quotes, which counted as `false` before.
