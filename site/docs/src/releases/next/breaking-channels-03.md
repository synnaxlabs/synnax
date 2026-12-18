---
section: breaking
topic: Channels
---

- The update changes each channel name in stored Arc automations and calculated channels
  to the path of the channel. Where several channels have the name, it picks the one
  with the highest key and adds the warning status "Chose one of several channels of a
  name". Where it cannot write the path, it keeps the name, and the automation or
  calculated channel does not compile until you change the name to the path. The warning
  status "Kept a channel name in text" names the line and column. An Arc automation that
  reads a channel in a group whose name Arc cannot read, such as `Stand A`, gets no
  warning status and shows only its compile error. Rename the group, then change the
  name to the path.
