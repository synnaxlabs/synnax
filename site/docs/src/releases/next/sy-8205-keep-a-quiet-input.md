---
section: minor
---

- A calculated channel can read channels with different indexes. It takes the last
  sample of each input, however old that sample is, live and in past data. So you can
  write an offset once and use it from then on. The fastest input sets the output times,
  and when it stops, the other inputs do. When a live input has no sample yet, the
  channel shows "Input has no value". See
  [output times](/reference/channels/calculated#output-times).
