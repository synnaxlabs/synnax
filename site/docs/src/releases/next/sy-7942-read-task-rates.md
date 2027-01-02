---
section: minor
---

- When you set only one of the two rates of a read task in a client, the default of the
  other one moves to fit it. A sample rate of 2 Hz alone gives a stream rate of 2 Hz.
- The Core and the clients refuse to save a read task whose stream rate is above its
  sample rate, with the error on the stream rate. A stored task with such rates still
  opens, so you can fix it.
