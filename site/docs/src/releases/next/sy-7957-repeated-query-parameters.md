---
section: minor
---

- An HTTP endpoint and the health check of an HTTP server can repeat a query parameter
  name, such as `?id=7&id=9`, and send each value. The Driver sends query parameters in
  the order that you give them, not sorted by name, and an API key goes last.
