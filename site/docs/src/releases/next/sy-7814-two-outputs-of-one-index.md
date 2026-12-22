---
section: minor
---

- An Arc automation can send one value to several channels that share an index, such as
  `x -> out_a` and `x -> out_b`. Before, it stopped with an error. When a function
  writes a timestamp to the index by name, and one sample to a channel of that index,
  the sample takes that timestamp.
