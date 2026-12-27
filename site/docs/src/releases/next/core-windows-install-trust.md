---
section: breaking
topic: Core on Windows
---

- On Windows, the Core reads a config file only when you pass its path with `--config`.
  Before, it also read `\usr\local\synnax\config.yaml`. When that file exists, each
  command that used its data or certificates folder stops, such as `synnax start` and
  `synnax service install`. Check the file, copy it to a folder that only administrators
  can change, delete the old file, and pass the new path. If you do not need the file,
  delete it. The installer of the Core ignores the file.
- On Windows, `synnax start` and `synnax cert` now keep certificates in
  `%LOCALAPPDATA%\Synnax\certs` of the account that runs the command. Before, they used
  `\usr\local\synnax\certs`. When certificates are still there, the commands stop and
  name both folders.
  - For certificates that Synnax made, we recommend new ones. Delete the old files,
    start the Core with `--auto-cert`, and install the new `ca.crt` on each client
    computer. If `listen` is a list, run `synnax cert ca` and `synnax cert node <host>`
    instead.
  - To keep the certificates, copy them to the new folder, then delete the old files.
  - If one account runs `synnax cert` and another starts the Core, pass the same
    `--certs-dir` to both.
  - If a client reads `ca.crt` from the old folder, for example through
    `NODE_EXTRA_CA_CERTS`, give it the new path.
- An installed `SynnaxCore` service does not change. It reads
  `C:\ProgramData\Synnax\config.yaml` and the folders that the file names.
