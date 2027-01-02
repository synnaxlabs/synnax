---
section: breaking
topic: Channels
---

- The update renames each channel or folder whose name is empty, holds a `.`, or is not
  valid UTF-8. A `.` becomes `_`. It also removes the whitespace at the start and the
  end of each name. A channel with nothing left gets its key as its name, such as
  `channel_1048577`, and a channel folder gets the name `folder`. Of the channels that
  have the same name in the same folder, the one with the highest key keeps the name and
  the update renames the others. Of the folders that have the same name in the same
  folder, it renames all but one. Where a channel and a folder in the same folder have
  the same name, it usually renames the folder. At the top level, it also renames a
  channel named `Metrics`, each extra folder named `Metrics`, and a folder named like an
  Arc module when it holds a channel named like a member of that module that a stored
  automation reads. Each rename adds the warning status "Renamed channel" or "Renamed
  folder", which gives the old name and the reason. Update the old names in your
  scripts. The update also writes each new channel name into stored Arc automations and
  calculated channels. Where it cannot, it keeps the old name, also when another channel
  in the folder now has that name, such as a built-in channel. The warning status "Kept
  an old channel name in text" gives the line. Write the path of the channel that you
  mean there.
