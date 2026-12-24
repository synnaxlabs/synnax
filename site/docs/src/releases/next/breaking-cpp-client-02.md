---
section: breaking
topic: C++ client
---

- The `subject` of a `WriterConfig` is an `x::control::WriterSubject`, which has no
  `key`. A call that sets one fails to compile. The Core makes the key of each writer.
  To say what a writer works for, set `source`.
