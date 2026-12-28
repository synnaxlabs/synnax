---
section: breaking
topic: Scales
---

- The `scale` of a LabJack or EtherCAT read channel is now the key of a
  [scale](/reference/hardware/scales) in the Library, not a set of numbers in the task.
  An upgrade turns the scale of each stored channel into a Library item, named after the
  channel. In a script, make the scale with `client.scales.create`, then give its key to
  the channel. Python no longer has `Scale`, `LinearScale`, `MapScale`, `NoneScale`,
  `PolynomialScale`, and `TableScale` in `synnax.labjack` and `synnax.task`, and
  TypeScript no longer has them in `task`. The NI tasks keep their own scales.
