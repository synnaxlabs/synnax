---
section: minor
---

- See how much disk space each channel uses, before the disk is full.
  `client.disk_usage()` in Python and `client.diskUsage()` in TypeScript give the size
  of each channel, or of a time range.
- Preview a delete before you make it. `client.preview_delete()` and
  `client.previewDelete()` give the size of the data, the disk space that comes back,
  and each range that loses data.
- Delete old data and keep your tests: `client.delete()` takes `keep_ranges` (Python) or
  `keepRanges` (TypeScript), which keeps the samples inside every range.
