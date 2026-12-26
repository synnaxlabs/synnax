---
section: feature
---

### Encrypted connections to a new Core, with no certificate files

- A new Core from the Windows or macOS installer now encrypts its connections to other
  computers. It makes its own certificate. On the computer of the Core, `localhost`
  works without one.
- At first, only programs on that computer can connect. In the Synnax Core window, turn
  on **Let other computers connect**. On Windows, the Core also gets its rules in
  Windows Firewall.
- The desktop Console no longer needs `ca.crt`. The first time it reaches a Core that
  made its own certificate, it shows a short code. Compare it with the code in the
  Synnax Core window, and log in. When another computer later answers in place of that
  Core, the Console does not connect.
- A Core on a computer with a wrong clock still starts and records. The Synnax Core
  window says that other computers cannot connect until you correct the date.
- An update does not change a Core that you have. To encrypt it, turn on **Encrypt
  connections** in the Synnax Core window. Consoles, scripts, and Drivers on other
  computers must then use TLS. See
  [Let other computers connect](/reference/enterprise/service#let-other-computers-connect).
- A CA certificate that the Core makes is now valid for 20 years, not one. A CA that you
  have keeps its date.
- `synnax cert code` prints the code in a terminal, `synnax service set` takes
  `encryption` and `other-computers`, and a listener takes `plain-loopback`.
