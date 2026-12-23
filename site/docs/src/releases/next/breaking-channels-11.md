---
section: breaking
topic: Channels
---

- The `virtual` filter of a channel retrieve now keeps the output of a calculation,
  which is a virtual channel, and `virtual: false` leaves it out. To keep the stored
  channels and the calculated ones, filter on
  `or: [{ virtual: false }, { calculated: true }]` in TypeScript or
  `or_=[{"virtual": False}, {"calculated": True}]` in Python.
