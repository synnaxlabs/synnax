---
section: feature
---

### Keep more history on the same disk

The Core now compresses stored telemetry in the background. In our tests, a noisy
`float32` sensor took about a third of the space, and a valve that seldom moves took
almost none. There is nothing to set up. Each sample reads back exactly as it was
written, and live writes do not wait for the compression. The Core also compresses the
telemetry from before the update while the disk has space for it. See
[calculate your disk space](/reference/enterprise/requirements#calculate-your-disk-space).
