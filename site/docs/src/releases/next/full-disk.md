---
section: feature
---

### A full disk no longer stops the Core

A disk that fills up used to stop the Core, and every live value and control sequence
with it. Now the Core keeps running:

- About a week ahead, a "Disk almost full" status says how many days are left.
- With 1 GB left, or 5 % of a disk under 20 GB, the Core stops saving and goes on with
  live values and control. The Console shows "Not saving" in the top bar of every
  window.
- Once the disk has room, saving starts again on its own, and a status gives the time
  that was not saved.

A Driver on another computer keeps the data that it holds for the Core until the Core
can save it. A Kafka read task goes back to Kafka for the records of that time and saves
them. To change the limit, start the Core with `--disk-reserve`. A Core that is already
below the limit stops saving at its first start of this version, so free some space
first.
