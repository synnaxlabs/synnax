---
section: minor
---

- When you clear an optional field inside a device, server, task, or schematic, such as
  the client certificate of a TLS transport or the password of an MQTT broker, other
  sessions apply the change. Before, they reported "Failed to apply a change from
  another session" and fetched the record again, and a schematic or table could keep the
  cleared field as `null`.
