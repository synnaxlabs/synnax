---
section: breaking
topic: Driver
---

- `secure`, `SYNNAX_DRIVER_SECURE`, and `--secure` are deprecated. They still work in
  0.63 as the inverse of `insecure`, with a warning, and stop working in 0.64. `secure`
  and `insecure` that disagree are an error.
