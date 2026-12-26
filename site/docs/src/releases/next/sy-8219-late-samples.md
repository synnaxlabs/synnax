---
section: minor
---

- An Arc automation keeps running when a sample comes with a time that is too old for
  the channel it writes, such as when two sensors write one valve. The Core leaves out
  only that sample and shows the warning "Core left out samples", with each channel and
  its count. Before, the automation stopped. See
  [writes](/reference/control/arc/execution-model#writes).
- An old command of an Arc automation no longer undoes a newer one. When a command
  arrives more than 1 s older than the last command from a person, a script, or another
  automation on that channel, the Core stores it, does not send it on, and shows the
  warning "Old commands stored, not sent on".
