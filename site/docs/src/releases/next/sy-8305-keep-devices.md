---
section: breaking
topic: Devices
---

- The update moves every device that the Console or a Python device class could store,
  unless its address is not valid. It removes a device that it cannot move, and a
  warning status names the device and the reason. Look at the statuses after the update.
  It also reports these changes:
  - **EtherCAT**: a device with no network goes under a master named "No network".
    Connect it and let the Driver scan. If it has no serial number, select the found
    device in each task.
  - **MQTT**: a broker whose client certificate files cannot be read moves without the
    client certificate. Add the certificate again.
  - **HTTP**: a host holds no query and no login now. One parameter, such as
    `10.0.0.5?token=abc`, becomes the API key of a server with no auth. Several
    parameters, or one beside a login, move to each request of the tasks and to the
    health check. Their values then stand in the ICD of each task as plain text and go
    out with each export of the ICD. A request that sets the same parameter keeps its
    own value and sends only that one. A login in the host becomes basic auth. Beside an
    API key, it is left out.
  - **Modbus, OPC UA, and HTTP**: a timeout, retry, or request limit that is out of
    range takes the nearest value.
