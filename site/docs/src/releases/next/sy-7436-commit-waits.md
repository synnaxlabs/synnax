---
section: breaking
topic: Storage
---

- An explicit `commit` or `commit_result` now returns only once the samples are on the
  disk of the Core, also with auto-commit on, which is the default. Before, with
  auto-commit on, it returned first and the Core saved the samples later, so a Core that
  stopped without warning could lose them. Each call can now take longer. If your code
  calls `commit` after each small write, commit every few seconds instead, or remove the
  calls and keep auto-commit on. A write with auto-commit on does not wait, as before.
  When the save fails, that `commit` returns the error, not a later call. This applies
  to every client and to `synnax_writer_commit` in the C library. See
  [auto-commit](/reference/client/write-data#auto-commit).
