---
section: breaking
topic: Channels
---

- The upgrade removes index channels, such as `daq_time`. Each data channel keeps its
  samples and their times. A line plot with `daq_time` as its X axis shows time. An Arc
  automation or a calculation that reads `daq_time` now reads `time.of` of a data
  channel. An automation that writes `daq_time` and a data channel that it timed stops,
  and a status names the line to remove. An automation that writes only `daq_time` now
  writes to `daq_time_extra`. A schematic button or input that writes to `daq_time`
  shows a deleted channel. An HTTP or OPC UA read task with two index channels in one
  read becomes two tasks. When a view shows `daq_time`, or a write task sends it, a
  calculated channel with the same name takes its place. A script that reads `daq_time`
  can fail, so change it to read the times of a data channel. See
  [Time](/reference/channels#time) for each case. An import of a 0.62 file changes it in
  the same way. See
  [files that use an index channel](/reference/visualize/share#files-that-use-an-index-channel).
