---
section: minor
---

- `max_retries` in the C++ client, the C library, and LabVIEW now sets how many times
  the client retries a request that fails to reach the Core, when the Core lists the
  request as safe to send again. The default is 3. Before, the option had no effect.
