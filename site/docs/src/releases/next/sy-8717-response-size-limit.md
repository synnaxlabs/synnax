---
section: minor
---

- The TypeScript and Python clients read a response of at most 512 MiB. A larger one
  fails its request with a `ReceiveOverflow` error that names the limit. Telemetry reads
  and file downloads have no limit, since they stream.
