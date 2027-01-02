---
section: breaking
topic: Channels
---

- A channel now has a handle and a name. The handle, such as `pt_01`, is how scripts,
  Arc automations, and calculated channels refer to the channel. It holds letters,
  digits, and `_`. The name is free text for people, such as "Ox tank pressure". When
  you create a channel with a name only, the Core makes the handle from the name, in
  lowercase. See [handles and names](/reference/channels#handles-and-names).
- The update makes each channel name of 0.62 the handle of the channel, so a script that
  uses the name continues to work. The name of the channel is then empty, and the
  Console shows the handle.
- `ch.name` now returns the free text, which can be empty. Use `ch.handle` in Python,
  TypeScript, and C++ to refer to a channel.
- `channels.rename` now changes the name, and a handle that comes from the name follows
  it: "Ox tank pressure" gives `ox_tank_pressure`. To set another handle, use
  `channels.dispatch`. See
  [what a new name changes](/reference/channels/rename-and-delete#what-a-new-name-changes).
- Two channels in one folder can no longer have handles that differ only in case, and a
  script finds a channel by its handle in any case. Arc still reads the exact case.
- The `retrieve_if_name_exists` option of `channels.create` is now `retrieve_if_exists`,
  `retrieveIfExists` in TypeScript, and it matches the handle. The `name` filter of a
  channel retrieve is now `handle`. A retrieve can sort by `handle` or by `name`, and a
  channel with no name sorts by its handle. After a sort by `name`, give the cursor the
  name of the last channel, or its handle when it has no name.
- `Frame.names` is now `Frame.paths`. In TypeScript, `Frame.uniqueNames` is now
  `Frame.uniquePaths`, the `colType` of a frame keyed by text is `"path"`, and
  `channel.Name` is now `channel.Path`.
- A frame that Python reads by key, its `to_df()` table, and a CSV or TDMS export now
  name each channel by its path, such as `stand_a.pt_01`. A channel outside all folders
  keeps its column.
- A handle is unique in its folder, not in the whole Core, so two channels in different
  folders can have the same handle. A handle alone now finds only the channel at the top
  level, in Arc automations, calculated channels, and each Python and TypeScript call
  that takes a channel, such as `channels.retrieve`, `channels.delete`, reads, writes,
  and streamers. To find a channel in a folder, use its path, such as `stand_a.pt_01`.
  See [folders and paths](/reference/channels#folders-and-paths). Change the names in
  your scripts to paths.
- To find a channel in a folder by its path, a user now needs `retrieve` access to that
  folder and to each folder above it. Without it, the Core answers that the channel does
  not exist. The built-in Owner, Engineer, Operator, and Viewer roles have this access.
  A role of your own that names only channels does not, and neither does the Driver
  role, which a script has when it uses the key of a Driver. Give such a role `retrieve`
  on the folders, or find the channel by its key, which needs access to the channel
  only.
