---
section: breaking
topic: Channels
---

- A channel name is now unique in its folder, not in the whole Core, so two channels in
  different folders can have the same name. A name with no `.` now finds only the
  channel at the top level, in Arc automations, calculated channels, and each Python and
  TypeScript call that takes a channel name, such as `channels.retrieve`,
  `channels.delete`, reads, writes, and streamers. To find a channel in a folder, use
  its path, such as `stand_a.pt_01`. See
  [folders and paths](/reference/channels#folders-and-paths). Change the names in your
  scripts to paths.
- To find a channel in a folder by its path, a user now needs `retrieve` access to that
  folder and to each folder above it. Without it, the Core answers that the channel does
  not exist. The built-in Owner, Engineer, Operator, and Viewer roles have this access.
  A role of your own that names only channels does not, and neither does the Driver
  role, which a script has when it uses the key of a Driver. Give such a role `retrieve`
  on the folders, or find the channel by its key, which needs access to the channel
  only.
