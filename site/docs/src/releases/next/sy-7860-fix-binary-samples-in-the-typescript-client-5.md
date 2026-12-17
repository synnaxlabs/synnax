---
section: breaking
topic: TypeScript client
---

- `new Series` throws a `RangeError` when the data of a `string`, `json`, or `bytes`
  series is an encoded buffer whose length prefixes do not cover its bytes exactly.
