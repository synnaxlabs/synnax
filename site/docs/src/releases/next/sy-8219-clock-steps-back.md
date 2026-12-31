---
section: minor
---

- When the clock of the Driver's computer steps back, such as after a time sync, a task
  keeps running. The Core does not store the samples whose times it already holds, and
  live values stand still for about as long as the step. A task that has no spool,
  because the Driver cannot open the spool folder, can stand still for longer. The
  samples that waited then arrive at once, so an automation reads old values for a
  moment. See
  [when the clock steps back](/reference/enterprise/driver/core-outages#when-the-clock-steps-back).
