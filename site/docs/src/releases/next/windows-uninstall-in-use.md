---
section: minor
topic: Windows installer
---

- The Windows uninstaller of the Core waits up to 30 seconds for a `synnax-server.exe`
  that is in use. If it still cannot remove the file, it shows an error and you can try
  again. Before, it could leave the file behind and report success.
