---
section: breaking
topic: Arc
---

- A number where Arc needs a channel, such as `sensor -> average(1048577)`, fails to
  compile. Before, Arc read a whole number as the key of a channel. Write the name of
  the channel. The Core writes the name in stored Arcs, except where no channel has the
  key, and in a function that calls another function that uses the channel. Those calls
  did not work before.
