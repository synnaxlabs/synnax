---
section: breaking
topic: Arc
---

- A number where Arc needs a channel, such as `sensor -> average(source=1048577)`, fails
  to compile. Before, Arc read a whole number as the key of a channel. Write the name of
  the channel. The Core writes the name in stored Arcs that ran with a key. A key with
  no channel, and a key in an Arc that did not start before, stays and shows the error.
