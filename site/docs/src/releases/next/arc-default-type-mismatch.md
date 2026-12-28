---
section: breaking
topic: Arc
---

- A number is not a valid default for a series, string, or channel parameter, or a valid
  argument for a series parameter in a flow. Before, an Arc with
  `func count(s series i64 = 5)` could compile, and `s` was an empty series. Remove the
  default and pass a value, or for a string parameter use a string default.
