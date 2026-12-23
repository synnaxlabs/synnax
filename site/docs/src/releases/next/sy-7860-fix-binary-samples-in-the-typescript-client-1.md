---
section: breaking
topic: TypeScript client
---

- A sample of a `bytes` series is a `Uint8Array`, so no byte is lost. Before, `at` threw
  or parsed the sample as JSON, and iteration returned text. Use `asString` or
  `toStrings` to read text. To build a series, pass a list: `[new Uint8Array([1, 2])]`.
  A sample that is not a `Uint8Array` throws a `TypeError`, and `as("string")` throws.
