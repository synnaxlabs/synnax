---
section: breaking
topic: Names
---

- Two devices can no longer share a name in one project, whatever their types are. A
  Modbus server and an OPC UA server are both devices, and so are NI chassis, EtherCAT
  masters, and CAN buses. A device in no project shares its name with no device of any
  project. When the Core first starts on this version, it adds a number to each repeated
  name, such as "NI 9205 (1)", and lists the renamed devices in a status. A device that
  a scan finds gets a number in the same way. A script that creates or renames a device
  to a taken name now gets a validation error. To get a numbered name instead, pass
  `rename_if_taken=True` to the create in Python, or `{ renameIfTaken: true }` in
  TypeScript.
