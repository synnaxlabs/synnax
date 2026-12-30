---
section: breaking
topic: MQTT
---

- A Sparkplug B target of a write task holds its command channel in one `command` field.
  Python `mqtt.SparkplugWriteTarget(channel=key)` drops `channel` with no error, so the
  target sends no commands. Use `command=mqtt.ChannelWriteCommand(channel=key)`. In
  TypeScript, `channel` and `name` are type errors. A target that only names its command
  channel holds a `CreateWriteCommand`, and the Core creates the channel when you
  configure the task. A target whose command channel is missing, such as on import,
  holds no command. The update converts stored tasks.
