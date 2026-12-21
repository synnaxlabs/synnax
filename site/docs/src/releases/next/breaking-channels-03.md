---
section: breaking
topic: Channels
---

- The update changes each channel name in stored Arc automations and calculated channels
  to the path of the channel. Where several channels have the name, it picks the one
  with the highest key and adds the warning status "Chose one of several channels of a
  name". Where it cannot write the path, it keeps the name, and the automation or
  calculated channel does not compile until you change the name to the path. The warning
  status "Kept a channel name in text" names the line and column. A path with a name
  that Arc cannot read alone, such as `Stand A`, goes in single quotes:
  `'Stand A.pt_01'`.
