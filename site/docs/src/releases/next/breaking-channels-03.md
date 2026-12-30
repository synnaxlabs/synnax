---
section: breaking
topic: Channels
---

- The update changes each channel name in stored Arc automations and calculated channels
  to the path of the channel. Where several channels have the name, it picks the one
  with the highest key and adds the warning status "Chose one of several channels of a
  name". Where it cannot write the path, it keeps the name. Until you change the name to
  the path, the automation or calculated channel does not compile, or it runs without
  the channel. A deployed automation that does not compile does not start after the
  update. The warning status "Kept a channel name in text" names the automation or
  calculated channel, the line, and the column. A path with a name that Arc cannot read
  alone, such as `Stand A`, goes in single quotes: `'Stand A.pt_01'`.
