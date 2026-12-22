---
section: breaking
topic: TypeScript client
---

- `TelemValue` includes `Uint8Array`, so TypeScript can report code that handles each
  type of a value, such as the values of `frame.latest()`. Add a case for `Uint8Array`.
