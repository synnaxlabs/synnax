---
section: breaking
topic: TypeScript client
---

- `controlSubject` in `openWriter` takes no `key`. The Core makes a key for each writer,
  and the writer holds it as `subjectKey`. To check if your writer controls a channel,
  compare that key with `subject.key` in the control state of the channel. To say what a
  writer works for, such as a schematic, set `source`.
