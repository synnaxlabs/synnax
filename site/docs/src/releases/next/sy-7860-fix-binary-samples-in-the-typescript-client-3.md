---
section: breaking
topic: TypeScript client
---

- A `Uint8Array` that you write to a `bytes` channel is one sample. Before, the writer
  sent it as encoded samples. To write encoded samples, pass a
  `new Series({ data, dataType: "bytes" })`.
