---
section: minor
---

- A function call with no trigger that only writes a channel, such as `open(valve)`,
  runs once each time its stage starts. Before, the Arc did not start when the call gave
  the channel by position. With `open(target=valve)`, the call wrote again and again
  while the stage was active if a line such as `valve = b_vlv_cmd` changed the channel.
- A function call with no trigger that reads a channel runs on each new value of that
  channel. Before, it ran again and again while its stage was active.
