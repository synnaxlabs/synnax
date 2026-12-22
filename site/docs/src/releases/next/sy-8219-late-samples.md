---
section: minor
---

- An Arc automation keeps running when a sample comes with a time that is too old for
  the channel it writes, such as when two sensors write one valve. The Core sends the
  sample on. It stores a command right after the newest one, so the history shows the
  commands in the order in which they arrived. With two read tasks on one valve, the
  stored time of a command can be later than the time of its sample by up to about the
  time between two sends of a task. It does not store a late sample of any other
  channel, and shows the warning "Samples not in the history", with each channel and its
  count. Before, the automation stopped. See
  [writes](/reference/control/arc/execution-model#writes).
- An old command of an Arc automation no longer undoes a newer one. When a command
  arrives more than 1 s older than the last command from a person, a script, or another
  automation on that channel, the Core stores it, does not send it on, and shows the
  warning "Old commands stored, not sent on".
