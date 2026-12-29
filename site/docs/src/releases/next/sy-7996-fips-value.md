---
section: breaking
topic: FIPS mode
---

- `--fips`, `SYNNAX_FIPS`, and `fips` in a config file must be `true` or `false`.
  Before, the Core read another value, such as `on`, as `false`. Now it does not start.
