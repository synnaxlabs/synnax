---
section: breaking
topic: Embedded Driver
---

- The embedded Driver keeps its state in `embedded-driver/` in the data directory of the
  Core, not in its working directory. The state holds the Driver's API key and the OPC
  UA client certificate and key, so backups of the data directory now hold them too. The
  update replaces the API key in the `embedded-driver-key` file with a new key and
  deletes that file.
