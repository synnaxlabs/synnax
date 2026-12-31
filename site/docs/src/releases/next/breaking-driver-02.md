---
section: breaking
topic: Driver
---

- The Driver keeps an outbox of Arc status sets and range changes in a `data` folder. On
  Linux, the folder is `/var/lib/synnax-driver/data/`, and the `synnax` service user
  owns it. Run `sudo synnax-driver install` after the upgrade to create it. Until then,
  the Driver status shows "Failed to open outbox", and Arc tasks that set statuses or
  use ranges fail to start. Elsewhere, the folder is next to the state file, so the
  folder of the state file must be writable.
