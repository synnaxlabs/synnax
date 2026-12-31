---
section: breaking
topic: Driver
---

- An input that sends decimals now needs a `float32` or `float64` channel, so no value
  loses its fraction. These are each analog input and thermocouple of an NI or LabJack
  device, each NI counter input but the edge count, each entry with a float data type of
  an OPC UA, EtherCAT, Modbus, or Allen-Bradley task, and each input with a scale. When
  you deploy a task with such an input on a whole number channel, the Core changes the
  channel to a float. The channel keeps its name, its key, and its stored samples. The
  update alone changes no channel.
