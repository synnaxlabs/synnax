---
section: minor
---

- A Driver task can now go on with its live data while it waits for the Core to answer a
  commit. Before, the task sent no live data until the answer came.
- In the C++ client, the new `Writer::start_commit` sends a commit and returns before
  the Core answers it, so you can go on with writes. The function that you pass gets the
  result later. If the commit fails, that function does not run, and `close` returns the
  error.
