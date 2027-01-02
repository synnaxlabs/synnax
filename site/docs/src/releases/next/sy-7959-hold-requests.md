---
section: minor
---

- The Driver now obeys the `Retry-After` header of an HTTP server that answers 429
  or 503. It sends the server no requests until the wait ends, for at most 60 s, and the
  status of the task shows the wait. A command that waits goes out after it, which can
  be more than 60 s late.
