---
section: breaking
topic: C++ client
---

- The `subject` of a `WriterConfig` is an `x::control::WriterSubject`, which has no
  `key`. A call that names `key` fails to compile, but the one value in
  `.subject = {"rig"}` now sets the name. The Core makes the key of each writer, which
  `subject_key()` returns. To say what a writer works for, set `source`.
