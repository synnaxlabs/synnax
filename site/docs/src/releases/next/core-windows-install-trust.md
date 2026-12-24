---
section: breaking
topic: Core on Windows
---

- On Windows, the Core reads a config file only when you pass its path with `--config`.
  Before, it also read `\usr\local\synnax\config.yaml`. When that file exists, each
  command that used its data or certificates folder stops, such as `synnax start` and
  `synnax service install`. Check the file, move it to a folder that only administrators
  can change, and pass its new path. If you do not need it, delete it.
- On Windows, `synnax start` and `synnax cert` now keep certificates in
  `%LOCALAPPDATA%\Synnax\certs` by default. Before, they used `\usr\local\synnax\certs`.
  When your certificates are still there, the commands stop and name both folders. We
  recommend new certificates: delete the old files, start the Core with `--auto-cert`,
  and install the new `ca.crt` on each client computer. To keep the old ones, move them
  to the new folder.
- An installed `SynnaxCore` service does not change. It reads
  `C:\ProgramData\Synnax\config.yaml` and the folders that the file names.
