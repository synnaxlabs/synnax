---
section: breaking
topic: Channels
---

- A channel name is now unique in its group, not in the whole Core, so two channels in
  different groups can have the same name. A name with no `.` now finds only the channel
  at the top level, in Arc automations, calculated channels, and each Python and
  TypeScript call that takes a channel name, such as `channels.retrieve`,
  `channels.delete`, reads, writes, and streamers. To find a channel in a group, use its
  path, such as `stand_a.pt_01`. See
  [groups and paths](/reference/channels#groups-and-paths). Change the names in your
  scripts to paths.
