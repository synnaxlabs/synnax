---
section: breaking
topic: Client environment variables
---

- Driver: the embedded Driver of a Core ignores the `SYNNAX_DRIVER_` variables that set
  the connection, such as `SYNNAX_DRIVER_HOST`, and always connects to its own Core.
  Before, a variable for a standalone Driver could send it to another Core.
