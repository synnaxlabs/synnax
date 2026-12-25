---
section: feature
---

### Run the Core as a service on macOS, and see why it stopped

- Run the Core as a service on a Mac with `sudo synnax service install`. It starts with
  the computer, with no user logged in, and `synnax update` updates it. See
  [Run the Core as a service](/reference/enterprise/service).
- On Windows and macOS, `synnax service status` tells every user of the computer why the
  Core stopped, such as the program that uses its port, and which tasks and clients save
  data now.
- `synnax service start` prints each step, waits until the Core is ready, and fails with
  the cause when the Core cannot start. Every user who is logged in can start a stopped
  Core. Only an administrator can stop it.
- `synnax service stop --hold` keeps the Core stopped, also after a restart of the
  computer, until an administrator starts it.
- A Windows service now starts again when the Core stops with an error, not only after a
  crash. After the update, restart the computer once to turn this on.
