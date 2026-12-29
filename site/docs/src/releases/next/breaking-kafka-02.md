---
section: breaking
topic: Kafka
---

- Read tasks in code take `topics`: `topic` and `records` move into a list of
  `kafka.ReadTopic(name=..., records=[...])`. Python `kafka.ReadConfig` drops `topic`
  and `records` with no error, so the task holds no topics and fails when it is
  configured. In TypeScript, `topic` and `records` are type errors. The update converts
  stored tasks.
