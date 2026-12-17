---
section: minor
---

- In the TypeScript client, `new TimeStamp("1781000060000000003")` reads a string of
  digits, with an optional sign, as nanoseconds since the Unix epoch, the same as the
  timestamp schema. Before, it threw an error, so a year such as `"2026"` now gives a
  timestamp 2026 ns after the epoch, not an error. The schema no longer reads an empty
  string as 0 or a hex string such as `"0x10"` as a timestamp.
