---
section: feature
---

### Write a channel with an arrow in an Arc function

A function body can now write a channel with `value -> channel`, as a flow does. The
target can be a channel, a `chan` parameter, a `chan` field of a struct, or a variable
that names a channel. `channel = value` still works. See
[channel writes](/reference/control/arc/reference/statements#channel-writes).
