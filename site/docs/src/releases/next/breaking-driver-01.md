---
section: breaking
topic: Driver
---

- On Linux, root owns the folder of the Driver binary, `/var/lib/synnax-driver/bin/`.
  Before, the `synnax` service user owned it. To change the owner on an existing
  install, run `sudo synnax-driver install` again, then
  `sudo systemctl enable --now synnax-driver`, because `install` stops and disables the
  service.
