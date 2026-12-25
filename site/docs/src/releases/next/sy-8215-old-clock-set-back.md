---
section: breaking
topic: Storage
---

- Data from 0.61 or older, written while a computer's clock was set back, can lose
  samples in this release. After the update, the Core checks old data in the background.
  Where timestamps go backwards, it removes the samples that are out of order, with the
  values that the same timestamps time in other channels. The Core log then has a
  warning with the key that holds the timestamps, the number of samples, and the time
  range. Samples that share a timestamp and are in order stay. Until the check reaches
  that data, a read or a calculation over it can fail with an error or leave out those
  samples.
