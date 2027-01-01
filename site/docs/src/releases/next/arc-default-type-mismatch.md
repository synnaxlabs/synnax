---
section: breaking
topic: Arc
---

- A number is not a valid default for a series, string, or channel parameter, or a valid
  argument for a series parameter in a flow. Before, an Arc with
  `func count(s series i64 = 5)` could compile, and `s` was an empty series. Remove the
  default and pass a value, or for a string parameter use a string default.
- A number is not a valid default for a `bool` parameter, such as
  `func check(enabled bool = 1)`. Such an Arc worked in a flow before, and now fails to
  compile. The Core does not change stored Arcs. Write `true` or `false`. To keep the
  old value, write `true` for an integer other than 0, and `false` for 0 or any number
  with a decimal point or a unit.
