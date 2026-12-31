---
section: breaking
topic: MQTT
---

- A tag of a Sparkplug B edge node task holds its command channel in one `command`
  field. Python `mqtt.EdgeTag(command_channel=key)` drops `command_channel` with no
  error, so the tag rejects commands. Use
  `command=mqtt.ChannelEdgeCommand(channel=key)`. In TypeScript, `commandChannel` and
  `commandChannelName` are type errors. A tag that only names its command channel holds
  a `CreateEdgeCommand`, and the Core creates the channel when you configure the task.
  Before, the tag rejected commands with no error. The update converts stored tasks.
