---
section: minor
topic: Arc
---

- A write through a variable that names a channel, such as `2 -> valve`, goes to the
  channel that the variable names in that stage. Before, when the same stage pointed the
  variable at another channel with `valve = b_vlv_cmd`, a constant went to the channel
  that the variable named before.
