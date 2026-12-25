---
section: breaking
topic: Kafka
---

- A write task that used the channel name as the record key now holds the name that the
  channel had at the update, as fixed text. When you rename the channel, change the
  record key in the task too.
