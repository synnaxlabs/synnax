---
section: minor
---

- When the Python client cannot reach the Core, every request raises `Unreachable` with
  "Cannot reach Core at host:port", as the TypeScript client does, then the cause.
  Before, only some requests named the Core, with "Failed to reach cluster at
  host:port".
