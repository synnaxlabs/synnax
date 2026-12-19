---
section: breaking
topic: Driver
---

- A boolean environment variable or flag of the Driver, such as `--correct-skew` or
  `SYNNAX_DRIVER_CORRECT_SKEW`, must be `true`, `false`, `yes`, `no`, `1`, or `0`, in
  any case. Another value, such as `on` or `off`, is an error. Before, the Driver read
  it as `false`, or as `true` for a variable with a `true` default.
  `SYNNAX_DRIVER_SECURE` now also takes `yes` and `no`, and an empty variable is unset,
  so `SYNNAX_DRIVER_SECURE=` keeps the saved value.
