---
section: feature
---

### Keep more history on the same disk

The Core now compresses stored telemetry in the background. In our tests, a noisy
`float32` sensor took about a third of the space, and a valve that seldom moves took
almost none. There is nothing to set up. Each sample reads back exactly as it was
written, and live writes do not wait for the compression. To plan a disk, see
[calculate your disk space](/reference/enterprise/requirements#calculate-your-disk-space).
To slow this work on a hard disk that spins, or to turn it off, see
[`--background-disk-rate` and `--no-compression`](/reference/enterprise/cli-reference#start).

The Core compresses telemetry from before 0.63 once no backup from before 0.63 is left.
To start earlier, see
[free the space of data from before 0.63](/reference/enterprise/upgrade#free-the-space-of-data-from-before-063).
