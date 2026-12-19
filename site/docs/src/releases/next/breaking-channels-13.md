---
section: breaking
topic: Channels
---

- In Python, `channels.create` no longer takes `expression` or `operations`. Use
  `calculations.create(name=..., expression=...)` to create a calculation and its
  virtual channel. The `output` of the calculation holds the key of the new channel.
