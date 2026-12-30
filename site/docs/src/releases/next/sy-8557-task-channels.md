---
section: minor
---

- Choose the channel of each field that a task reads or writes. **Channel** takes a
  channel that exists, or **Create channel**: the Core makes the channel when you deploy
  the task. A field keeps its channel, with its name and its history, when you change
  its topic, path, port, or message format, and when you switch it off and on. The new
  **Folder** field of a task holds the new channels. In Python and TypeScript,
  `configure` creates each channel that your config leaves out. This works for every
  task that reads or writes a device or a message.
