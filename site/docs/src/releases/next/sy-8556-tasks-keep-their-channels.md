---
section: breaking
topic: Driver
---

- A read or write task of an NI, LabJack, OPC UA, EtherCAT, or Modbus device now keeps
  the channel of each of its entries. Before, the device kept one channel for each port,
  node, or register, and each new task on it used that channel. The update gives the
  entries of your tasks the channels that they used. A new entry gets a new channel,
  unless you select one that exists.
- After the update, a device no longer shows which channel belongs to a port that no
  task uses. The channel stays, with its data. To use it again, select it in the task.
