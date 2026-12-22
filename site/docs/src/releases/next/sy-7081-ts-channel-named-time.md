---
section: breaking
topic: TypeScript client
---

- In a write, `time` is the time of the samples, not a channel of that name, unless the
  writer opened on a channel named `time`. A one-call `client.write` always reads it as
  the time. A write that holds only `time` fails. To write to a channel named `time`,
  use its key.
