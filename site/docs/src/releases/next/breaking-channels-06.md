---
section: breaking
topic: Channels
---

- The update gives a new handle to each channel whose name cannot be a handle, such as
  `tank.pressure` or `Tank Pressure`, which become `tank_pressure` and `Tank_Pressure`.
  The channel keeps the old text as its name. Of the channels that have the same name in
  the same folder, the one with the highest key keeps it as its handle, and each other
  one gets a number. A channel at the top level with the handle `metrics` also gets a
  number, because the folder of the Core metrics has it. Each new handle adds the
  warning status "Changed handle of channel", which gives the old name and the reason.
  Update the old names in your scripts. The update also writes each new handle into
  stored Arc automations and calculated channels. Where it cannot, it keeps the old
  name, and the warning status "Kept an old channel name in text" gives the line. Write
  the path of the channel that you mean there.
