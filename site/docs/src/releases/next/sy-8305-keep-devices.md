---
section: breaking
topic: Devices
---

- The update moves every device that the Console or a Python device class could store. A
  device that cannot move, such as one with a host that is not valid, is removed, and a
  warning status names it and the reason. Look at the statuses after the update. The
  update also reports each device that it changed:
  - **EtherCAT**: a device with no network goes under a master named "No network".
    Connect it and let the Driver scan. If it has no serial number, select the found
    device in each task.
  - **MQTT**: a broker whose client certificate files cannot be read moves without the
    client certificate. Add the certificate again.
  - **HTTP**: a query in the host, such as `10.0.0.5?token=abc`, moves to each request
    of the tasks and to the health check. A request that sets the same parameter keeps
    its own value and sends only that one.
  - **Modbus**: a timeout, retry, or request limit that is out of range takes the
    nearest value.
