---
section: breaking
topic: Kafka
---

- Write tasks in code take `targets`: Python `kafka.WriteConfig` drops `topic`,
  `record_key`, `record`, and `channels` with no error, so the task has no targets and
  fails when it is configured. In TypeScript, these are type errors. Python and
  TypeScript remove `kafka.WriteChannel`, `kafka.Record`, and `kafka.RecordKey`. The
  update converts stored tasks.
