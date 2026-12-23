---
section: breaking
topic: TypeScript client
---

- In a write, `time` is the time of the samples, never a channel of that name. A writer
  that opens with `time` in its channels fails: remove `time` from the list. A write
  that holds only `time` fails. To write to a channel named `time`, open the writer with
  its key and use the key in the write.
