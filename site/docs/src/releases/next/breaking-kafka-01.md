---
section: breaking
topic: Kafka
---

- Read tasks in code take an ICD: `kafka.ReadField` is removed, and each record takes an
  `icd` key and its `messages`. The update converts stored tasks.
