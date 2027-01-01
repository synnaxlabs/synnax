---
section: minor
---

- See how much disk space each channel uses, before the disk is full.
  `client.disk_usage()` in Python and `client.diskUsage()` in TypeScript give the size
  of each channel, or of a time range, and the size and free space of the disk. Set
  `deletable` to count only what a delete would take.
- Preview a delete before you make it. `client.preview_delete()` and
  `client.previewDelete()` give the size of the data, the disk space that comes back,
  and each range that loses data.
- Delete old data and keep your tests: `client.delete()` takes `keep_ranges` (Python) or
  `keepRanges` (TypeScript), which keeps the samples inside every range.
- The `ts_size_gb` channel of the Core now gives the space that the telemetry uses on
  disk. It used to give the size of the samples, so its value changes with the update.
