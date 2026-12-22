---
section: minor
---

- A calculated channel can read channels with different indexes. For each sample of its
  primary input, it takes the last sample of each other input, however old that sample
  is, live and in past data. So you can write an offset once and use it from then on.
  When a live input has no sample yet, the channel shows "Input has no value". See
  [pair inputs by sample time](/reference/channels/calculated#pair-inputs-by-sample-time).
