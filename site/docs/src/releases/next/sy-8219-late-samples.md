---
section: minor
---

- An Arc automation keeps running when a sample comes with a time that is too old for
  the channel it writes, such as when two sensors write one valve. The Core leaves out
  only that sample and shows the warning "Core left out samples", with each channel and
  its count. Before, the automation stopped. See
  [writes](/reference/control/arc/execution-model#writes).
