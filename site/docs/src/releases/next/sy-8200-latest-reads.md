---
section: minor
---

- A read of the latest values of a calculated channel gives as many values as you ask
  for, or all that exist. Before, a calculation with fewer outputs than inputs, such as
  an average over a time window, gave too few. When a calculation fails in the middle of
  a read over HTTP, the read now ends with the error instead of as a success.
