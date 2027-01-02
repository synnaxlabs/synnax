---
section: minor
---

- While a `commit` waits for the disk, the Core now goes on with the later writes of the
  same writer, so live readers get that data at once. Before, the Core held those writes
  until the commit was on disk. This helps a writer with auto-commit off that sends
  writes before it has the answer to its `commit`.
