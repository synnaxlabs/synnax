---
section: minor
---

- An OPC UA task on a server whose **Trust** is **First certificate** waits until the
  Driver saves the server certificate. Until then, a read task shows a warning that says
  "Waiting for the server certificate to be trusted". A write task drops each command
  and shows the same text in its warning. Each task works within seconds of the save.
  See
  [Server certificate](/reference/hardware/opc-ua/connect-server#server-certificate).
