---
section: breaking
topic: Driver
---

- A Kafka, MQTT, or HTTP read task file from v0.62 can have a message with only a time
  field. If you import it into a Core that never had its time channel, the task does not
  start, and the error names the field. Choose a channel for the field in the task.
- An MQTT topic or HTTP path that you removed from a write task before the update, and
  add again after it, gets a new command channel. Point the schematics and Arc
  automations that command it to the new channel. An HTTP path that you removed from a
  read task gets new channels in the same way.
