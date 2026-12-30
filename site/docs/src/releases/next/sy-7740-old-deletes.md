---
section: minor
---

- After some deletes in older versions, the values of a channel showed one sample off
  their timestamps. The update moves those values to their true timestamps where the
  stored data proves the error. The Core log has a warning for each place, with the
  channel and the time range. A channel of text or JSON values keeps the old times.
