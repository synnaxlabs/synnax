---
section: feature
---

### A full disk no longer stops the Core

A disk that fills up used to stop the Core, and every live value and control sequence
with it. Now the Core keeps running:

- About a week ahead, a "Disk almost full" status says how many days are left.
- With 1 GB left, the Core stops saving and goes on with live values and control. The
  Console shows "Not saving" in the top bar of every window.
- Once the disk has room, saving starts again on its own, and a status gives the time
  that was not saved.

A Driver on another computer keeps the data that it holds for the Core until the Core
can save it. To change the 1 GB, start the Core with `--disk-reserve`. A Core that
already has less than 1 GB free stops saving at its first start of this version, so free
some space first.
