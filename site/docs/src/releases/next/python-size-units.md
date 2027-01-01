---
section: breaking
topic: Python client
---

- `Size` counts in steps of 1,000, as the Console and the other clients do. `Size.KB`,
  `Size.MB`, and `Size.GB` were steps of 1,024 in 0.62, so `Size.GB` is now 7 % smaller.
  A size prints as `1GB 500MB`, not as `1gb 500mb`. `Size.TB` and `tb` are new.
